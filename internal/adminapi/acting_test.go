package adminapi

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/coldmail-platform/platform/internal/admin"
)

// The HTTP half of acting for a user: the reason, the id, the unconfigured case, and the mapping of what the store answers. The move itself, the audit row in the same transaction and the release of the
// credits are proved by tests/harness against the real stores.

func TestActing_TheThreeRoutesCarryTheReasonAndTheAdminToTheStoreAndAnswerTheJob(t *testing.T) {
	for _, op := range []string{"cancel", "pause", "resume"} {
		act := &jmActing{do: func(_, adminID, jobID, _ string) (admin.JobSummary, error) {
			if adminID != adminLogin || jobID != jmJob {
				t.Errorf("%s: acted as %s on %s", op, adminID, jobID)
			}
			return jmSummary("cancelled"), nil
		}}
		r := newJMRig(t, func(d *Deps) { d.JobActing = act })
		rec := r.do(http.MethodPost, "/v1/admin/jobs/"+jmJob+"/"+op, `{"reason":"  customer asked on ticket 41  "}`)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", op, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: no Cache-Control: no-store", op)
		}
		b := jmBody(t, rec)
		job, _ := b["job"].(map[string]any)
		if job["id"] != jmJob || job["status"] != "cancelled" || job["user"] == nil || len(b) != 1 {
			t.Errorf("%s: the answer is %s", op, rec.Body.String())
		}
		// the HTTP layer hands the reason as it came; the STORE trims it and judges its length (admin.CleanReason)
		if len(act.calls) != 1 || act.calls[0] != op+" "+jmJob+"   customer asked on ticket 41  " {
			t.Errorf("%s: the store was asked %q", op, act.calls)
		}
	}
}

func TestActing_WithoutAJobStoreTheRoutesAreUnconfiguredAndABadIdComesFirst(t *testing.T) {
	r := newJMRig(t, nil) // neither JobActing nor JobMover
	jmRefused(t, r.do(http.MethodPost, "/v1/admin/jobs/"+jmJob+"/cancel", `{"reason":"no job store here"}`), 503, "module_unconfigured")
	jmRefused(t, r.do(http.MethodPost, "/v1/admin/jobs/not-a-uuid/cancel", `{"reason":"no job store here"}`), 404, "not_found")
}

func TestActing_TheBodyIsHeldToTheRulesOfEveryAdminBody(t *testing.T) {
	act := &jmActing{do: func(string, string, string, string) (admin.JobSummary, error) { return jmSummary("paused"), nil }}
	r := newJMRig(t, func(d *Deps) { d.JobActing = act })
	for _, body := range map[string]string{
		"an unknown member": `{"reason":"a good reason","user_id":"` + jmOwner + `"}`,
		"not an object":     `["a good reason"]`,
		"two objects":       `{"reason":"a good reason"}{"reason":"again"}`,
		"not json":          `reason=a good reason`,
	} {
		rec := r.do(http.MethodPost, "/v1/admin/jobs/"+jmJob+"/pause", body)
		jmRefused(t, rec, 400, "bad_request")
	}
	if len(act.calls) != 0 {
		t.Fatalf("a refused body reached the store: %v", act.calls)
	}
	// the control: the same request with a clean body is served
	if rec := r.do(http.MethodPost, "/v1/admin/jobs/"+jmJob+"/pause", `{"reason":"a good reason"}`); rec.Code != 200 {
		t.Fatalf("control: %d %s", rec.Code, rec.Body.String())
	}
}

func TestActing_TheStoresAnswersKeepTheirWords(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
		reason string
	}{
		"a refusal of the lifecycle": {&admin.MoveRefusedError{Why: "job_transition_illegal"}, 409, "conflict", "job_transition_illegal"},
		"a module that cannot":       {&admin.MoveRefusedError{Why: "job_module_cannot_pause"}, 409, "conflict", "job_module_cannot_pause"},
		"not paused":                 {&admin.MoveRefusedError{Why: "not_paused"}, 409, "conflict", "not_paused"},
		"busy":                       {&admin.MoveRefusedError{Why: "busy"}, 409, "conflict", "busy"},
		"a plain conflict":           {admin.ErrConflict, 409, "conflict", ""},
		"the audit row":              {admin.ErrAuditUnavailable, 503, "audit_unavailable", ""},
		"no reason":                  {admin.ErrReasonRequired, 400, "reason_required", ""},
		"an unknown job":             {admin.ErrNotFound, 404, "not_found", ""},
		"a disabled admin":           {admin.ErrNotAdmin, 403, "forbidden", ""},
		"a database break":           {errors.New("dial tcp 10.0.0.5:5432: connect: connection refused"), 500, "internal_error", ""},
	} {
		act := &jmActing{do: func(string, string, string, string) (admin.JobSummary, error) { return jmSummary("running"), c.err }}
		r := newJMRig(t, func(d *Deps) { d.JobActing = act })
		rec := r.do(http.MethodPost, "/v1/admin/jobs/"+jmJob+"/cancel", `{"reason":"a good reason"}`)
		details := jmRefused(t, rec, c.status, c.code)
		if c.reason != "" && details["reason"] != c.reason {
			t.Errorf("%s: details %v, want reason %q", name, details, c.reason)
		}
		if c.reason == "" && details["reason"] != nil {
			t.Errorf("%s: details %v", name, details)
		}
		if strings.Contains(rec.Body.String(), "10.0.0.5") || strings.Contains(rec.Body.String(), `"job"`) {
			t.Errorf("%s: the answer carries more than the refusal: %s", name, rec.Body.String())
		}
	}
}

func TestActing_TheMoveRefusedErrorIsAConflictAndOnlyThat(t *testing.T) {
	if m := classify(&admin.MoveRefusedError{Why: "x"}); m.Code != codeConflict || len(m.Details) != 2 {
		t.Errorf("a refused move is %+v", m)
	}
	if !errors.Is(&admin.MoveRefusedError{Why: "x"}, admin.ErrConflict) {
		t.Error("a refused move is not an ErrConflict")
	}
	if errors.Is(&admin.MoveRefusedError{Why: "x"}, admin.ErrNotFound) {
		t.Error("a refused move is a not found")
	}
}
