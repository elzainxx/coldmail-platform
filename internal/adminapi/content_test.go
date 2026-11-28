package adminapi

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coldmail-platform/platform/internal/admin"
)

// The HTTP half of the content views: a refusal of the audit row leaves NO content in the answer (the fake hands the handler real content AND the error, as a store that had a bug would; the answer must
// still hold none of it), the shapes are the spec's, the window's end is computed from the dial, and a malformed id or ordinal is a 404 that never reaches the store.

func TestContentViews_AnAuditRefusalLeavesNoContentInTheAnswer(t *testing.T) {
	for _, route := range []struct {
		name, path string
		arm        func(v *jmViews, err error)
	}{
		{"items", "/v1/admin/jobs/" + jmJob + "/items", func(v *jmViews, err error) {
			v.items = func(string, string, int) (admin.ItemsPage, error) {
				return admin.ItemsPage{Items: []admin.JobItem{{Ordinal: 1, Email: "ada@leak.example", Outcome: "valid"}}, NextCursor: "NEXT-" + jmSecret}, err
			}
		}},
		{"content", "/v1/admin/jobs/" + jmJob + "/content", func(v *jmViews, err error) {
			v.content = func(string) (admin.JobContentView, error) {
				return admin.JobContentView{Open: true, HasTemplate: true, Template: &admin.TemplateView{Subject: jmSecret, HTML: "<p>" + jmSecret + "</p>", Text: jmSecret}, MergeFields: []string{"first_name"}}, err
			}
		}},
		{"message", "/v1/admin/jobs/" + jmJob + "/items/3/message", func(v *jmViews, err error) {
			v.message = func(string, int) (admin.MessageView, error) {
				return admin.MessageView{Open: true, Subject: jmSecret, HTML: jmSecret, Text: jmSecret}, err
			}
		}},
	} {
		t.Run(route.name, func(t *testing.T) {
			// the control: with no error the very same fake's content IS in the answer, so the leak check below can fail
			ok := newJMRig(t, nil)
			route.arm(ok.views, nil)
			rec := ok.do(http.MethodGet, route.path, "")
			if rec.Code != 200 || !strings.Contains(rec.Body.String(), "leak.example") && !strings.Contains(rec.Body.String(), "SECRET-TEMPLATE-TEXT") {
				t.Fatalf("control: the content is not in a successful answer (%d): %s", rec.Code, rec.Body.String())
			}
			// the refusal
			r := newJMRig(t, nil)
			route.arm(r.views, admin.ErrAuditUnavailable)
			rec = r.do(http.MethodGet, route.path, "")
			jmRefused(t, rec, 503, "audit_unavailable")
			if body := rec.Body.String(); strings.Contains(body, "leak.example") || strings.Contains(body, "SECRET-TEMPLATE-TEXT") || strings.Contains(body, "first_name") || strings.Contains(body, "NEXT-") {
				t.Fatalf("a refused view carries content: %s", body)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Error("no Cache-Control: no-store")
			}
		})
	}
}

func TestContentViews_TheShapesAreTheSpecs(t *testing.T) {
	finished := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cleared := time.Date(2026, 11, 27, 12, 0, 1, 0, time.UTC)
	r := newJMRig(t, func(d *Deps) { d.ContentRetention = 7 * 24 * time.Hour })
	r.views.items = func(id, cursor string, limit int) (admin.ItemsPage, error) {
		if id != jmJob || cursor != "cur" || limit != 2 {
			t.Errorf("items asked for %s %q %d", id, cursor, limit)
		}
		return admin.ItemsPage{Items: []admin.JobItem{
			{Ordinal: 1, Email: "a@example.test", Outcome: "valid", Charge: "m1_own", Decision: "charge"},
			{Ordinal: 2, Email: "bad", Outcome: "malformed", Decision: "free"},
		}, NextCursor: "n2"}, nil
	}
	rec := r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/items?cursor=cur&limit=2", "")
	b := jmBody(t, rec)
	items, _ := b["items"].([]any)
	i1, _ := items[0].(map[string]any)
	i2, _ := items[1].(map[string]any)
	if rec.Code != 200 || b["next_cursor"] != "n2" || len(items) != 2 || i1["ordinal"] != float64(1) || i1["email"] != "a@example.test" || i1["outcome"] != "valid" || i1["charge"] != "m1_own" || i1["decision"] != "charge" ||
		i2["charge"] != nil || i2["decision"] != "free" {
		t.Fatalf("items: %d %s", rec.Code, rec.Body.String())
	}

	// the content of a live job: the window is open, and it closes the retention after the end of the job
	r.views.content = func(string) (admin.JobContentView, error) {
		return admin.JobContentView{Open: true, HasTemplate: true, FinishedAt: &finished, Template: &admin.TemplateView{Subject: "S", HTML: "<p>H</p>", Text: "T"}, MergeFields: []string{"city", "first_name"}}, nil
	}
	b = jmBody(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/content", ""))
	win, _ := b["window"].(map[string]any)
	tpl, _ := b["template"].(map[string]any)
	names, _ := b["merge_fields"].([]any)
	if win["open"] != true || win["expires_at"] != "2026-11-27T12:00:00Z" || tpl["subject"] != "S" || tpl["html"] != "<p>H</p>" || tpl["text"] != "T" || len(names) != 2 {
		t.Errorf("content: %v", b)
	}
	// a job that has not ended: the window has no end yet
	r.views.content = func(string) (admin.JobContentView, error) {
		return admin.JobContentView{Open: true, HasTemplate: true, Template: &admin.TemplateView{}, MergeFields: nil}, nil
	}
	b = jmBody(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/content", ""))
	win, _ = b["window"].(map[string]any)
	if win["open"] != true || win["expires_at"] != nil || b["merge_fields"] == nil {
		t.Errorf("a job that has not ended: %v (the names are [] on the wire, never null)", b)
	}
	// after the window: closed, no template, and the end is when the clearing happened
	r.views.content = func(string) (admin.JobContentView, error) {
		return admin.JobContentView{Open: false, HasTemplate: true, FinishedAt: &finished, ClearedAt: &cleared, MergeFields: []string{"city"}}, nil
	}
	rec = r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/content", "")
	b = jmBody(t, rec)
	win, _ = b["window"].(map[string]any)
	if win["open"] != false || win["expires_at"] != "2026-11-27T12:00:01Z" || b["template"] != nil || !strings.Contains(rec.Body.String(), `"template":null`) {
		t.Errorf("a cleared job: %v", b)
	}
	// a verify job has no template at all
	r.views.content = func(string) (admin.JobContentView, error) { return admin.JobContentView{}, nil }
	b = jmBody(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/content", ""))
	win, _ = b["window"].(map[string]any)
	if win["open"] != false || win["expires_at"] != nil || b["template"] != nil {
		t.Errorf("a job with no template: %v", b)
	}
	// the message
	r.views.message = func(id string, ordinal int) (admin.MessageView, error) {
		if id != jmJob || ordinal != 12 {
			t.Errorf("message asked for %s %d", id, ordinal)
		}
		return admin.MessageView{Open: true, Subject: "Hi", HTML: "<p>Hi</p>", Text: ""}, nil
	}
	rec = r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/items/12/message", "")
	b = jmBody(t, rec)
	if rec.Code != 200 || b["open"] != true || b["subject"] != "Hi" || b["html"] != "<p>Hi</p>" || b["text"] != "" {
		t.Errorf("message: %s", rec.Body.String())
	}
	r.views.message = func(string, int) (admin.MessageView, error) {
		return admin.MessageView{Open: false, Subject: "must not appear"}, nil
	}
	rec = r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/items/1/message", "")
	if strings.TrimSpace(rec.Body.String()) != `{"open":false}` {
		t.Errorf("an out-of-window message is %s, want exactly {\"open\":false}", rec.Body.String())
	}
}

func TestContentViews_WithoutTheDialTheWindowHasNoEnd(t *testing.T) {
	finished := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	r := newJMRig(t, nil) // ContentRetention 0
	r.views.content = func(string) (admin.JobContentView, error) {
		return admin.JobContentView{Open: true, HasTemplate: true, FinishedAt: &finished, Template: &admin.TemplateView{}}, nil
	}
	b := jmBody(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/content", ""))
	if win, _ := b["window"].(map[string]any); win["expires_at"] != nil {
		t.Errorf("a service that was not told the dial invented an end of the window: %v", win)
	}
}

func TestContentViews_AMalformedIdOrOrdinalIsNotFoundAndNeverReachesTheStore(t *testing.T) {
	r := newJMRig(t, nil)
	never := func() { t.Error("the store was reached") }
	r.views.items = func(string, string, int) (admin.ItemsPage, error) { never(); return admin.ItemsPage{}, nil }
	r.views.content = func(string) (admin.JobContentView, error) { never(); return admin.JobContentView{}, nil }
	r.views.message = func(string, int) (admin.MessageView, error) { never(); return admin.MessageView{}, nil }
	for _, p := range []string{
		"/v1/admin/jobs/x/items", "/v1/admin/jobs/x/content", "/v1/admin/jobs/x/items/1/message",
		"/v1/admin/jobs/" + jmJob + "/items/0/message", "/v1/admin/jobs/" + jmJob + "/items/-1/message", "/v1/admin/jobs/" + jmJob + "/items/abc/message",
		"/v1/admin/jobs/" + jmJob + "/items/+1/message", "/v1/admin/jobs/" + jmJob + "/items/1.5/message", "/v1/admin/jobs/" + jmJob + "/items/99999999999/message",
		"/v1/admin/jobs/" + jmJob + "/items/%EF%BC%91/message", "/v1/admin/jobs/" + jmJob + "/items/%20/message",
	} {
		jmRefused(t, r.do(http.MethodGet, p, ""), 404, "not_found")
	}
	// the control: an ordinal at the largest the column holds is a well-formed one and does reach the store
	r.views.message = func(_ string, ordinal int) (admin.MessageView, error) {
		if ordinal != 2147483647 {
			t.Errorf("ordinal %d", ordinal)
		}
		return admin.MessageView{}, admin.ErrNotFound
	}
	jmRefused(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/items/2147483647/message", ""), 404, "not_found")
}

func TestContentViews_ARouteTakesNoParameterItDoesNotKnow(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.items = func(string, string, int) (admin.ItemsPage, error) { t.Error("reached"); return admin.ItemsPage{}, nil }
	r.views.content = func(string) (admin.JobContentView, error) { t.Error("reached"); return admin.JobContentView{}, nil }
	r.views.message = func(string, int) (admin.MessageView, error) { t.Error("reached"); return admin.MessageView{}, nil }
	for _, p := range []string{"/items?email=a@b.c", "/content?expand=1", "/items/1/message?raw=1", "/items?limit=0", "/items?limit=201"} {
		jmRefused(t, r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+p, ""), 400, "validation_failed")
	}
}

func TestContentViews_ANotFoundFromTheStoreIsA404WithNothingElse(t *testing.T) {
	r := newJMRig(t, nil)
	r.views.message = func(string, int) (admin.MessageView, error) {
		return admin.MessageView{Open: true, Subject: jmSecret}, admin.ErrNotFound
	}
	rec := r.do(http.MethodGet, "/v1/admin/jobs/"+jmJob+"/items/5/message", "")
	jmRefused(t, rec, 404, "not_found")
	if strings.Contains(rec.Body.String(), "SECRET") {
		t.Errorf("a not found carries content: %s", rec.Body.String())
	}
}
