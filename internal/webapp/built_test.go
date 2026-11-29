package webapp

import (
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// THE BUILT APP AGAINST THE POLICY IT IS SERVED UNDER (Phase 8, chunk B4; Docs/security-review.md, section 5). The Content-Security-Policy of headers.go is `script-src 'self'` with `default-src 'none'` and
// `connect-src 'self'`: a built page that holds an inline script, an inline event handler, a javascript: address, or anything that loads from another origin does not work under it (and a build that needed
// 'unsafe-inline' for scripts to work would be a weaker policy). This test judges a built index.html (and the CSS next to it) against that policy.
//
// WHICH BUILD. With PLATFORM_WEB_DIR set (the `web` workflow sets it to web/dist after the build) the test reads THE REAL BUILD and fails on every violation it finds, and on a directory that is not a build (no
// index.html, or an index.html with no script: a page with no script is not the app). With it unset (the `go` workflow, a developer's `go test`) the real-directory half cannot run and says so; the
// checker itself is still proved, on a fixture of the shape Vite writes and on one fixture per violation, so that the instrument is known to go red before the real build is trusted to it.
//
// HOW INLINE STYLES ARE ALLOWED. The policy says `style-src 'self' 'unsafe-inline'`, and that is on purpose and for styles only: the sandboxed preview of a user's HTML (a srcdoc frame) inherits the embedder's policy
// and needs its own inline styles, and the app's own styling is the one built stylesheet. No hash and no nonce is used: a nonce would have to change at every response of a static file server, and a hash of
// every style the user's own HTML could carry cannot be known. Scripts get nothing: no 'unsafe-inline', no 'unsafe-eval', no hash, no nonce.
//
// NOT CHECKED (printed): the bodies of the built scripts (web/scripts/check-csp.mjs reads them for the sign-in service's names), what a browser actually does with the policy (the Playwright suite), and any
// file of the build other than index.html and the stylesheets it names.

const fixtureViteIndex = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <meta name="referrer" content="no-referrer" />
    <link rel="icon" href="data:," />
    <title>Coldmail</title>
    <script type="module" crossorigin src="/assets/index-Bx11WnSd.js"></script>
    <link rel="stylesheet" crossorigin href="/assets/index-CjSnwbL3.css">
  </head>
  <body>
    <div id="root"></div>
    <!-- No inline script anywhere. -->
  </body>
</html>`

// policyViolations judges one built page. stats.scripts counts the scripts found (an empty subject is not a pass).
func policyViolations(page string) (out []string, scripts int, err error) {
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		return nil, 0, err
	}
	own := func(u string) bool { // an address of this origin: a path, not a scheme and not protocol-relative
		u = strings.TrimSpace(u)
		return strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//")
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[strings.ToLower(a.Key)] = a.Val
				if strings.HasPrefix(strings.ToLower(a.Key), "on") && len(a.Key) > 2 {
					out = append(out, "an inline event handler: <"+n.Data+" "+a.Key+">")
				}
				if k := strings.ToLower(a.Key); (k == "href" || k == "src" || k == "action" || k == "formaction") && strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.Val)), "javascript:") {
					out = append(out, "a javascript: address in <"+n.Data+" "+a.Key+">")
				}
			}
			switch n.Data {
			case "script":
				scripts++
				src, hasSrc := attrs["src"]
				var body strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					body.WriteString(c.Data)
				}
				switch {
				case strings.TrimSpace(body.String()) != "":
					out = append(out, "an inline script: a <script> with a body")
				case !hasSrc:
					out = append(out, "a <script> with no src")
				case !own(src):
					out = append(out, "a script from another origin: "+src)
				}
			case "link":
				rel := strings.ToLower(attrs["rel"])
				if href := attrs["href"]; (strings.Contains(rel, "stylesheet") || strings.Contains(rel, "modulepreload") || strings.Contains(rel, "preload") || strings.Contains(rel, "prefetch") || strings.Contains(rel, "import")) && !own(href) {
					out = append(out, "a "+rel+" from another origin: "+href)
				}
			case "iframe", "object", "embed", "applet":
				out = append(out, "a <"+n.Data+"> in the page: the app's frames are made at run time (the sandboxed preview), never written into the page")
			case "base":
				out = append(out, "a <base>: the policy says base-uri 'none'")
			case "meta":
				if strings.EqualFold(attrs["http-equiv"], "refresh") || strings.EqualFold(attrs["http-equiv"], "content-security-policy") {
					out = append(out, "a <meta http-equiv="+attrs["http-equiv"]+">: a policy or a redirect that is not the server's")
				}
			case "form":
				if a, ok := attrs["action"]; ok && !own(a) && strings.TrimSpace(a) != "" {
					out = append(out, "a form that posts to another origin: "+a)
				}
			case "img", "source", "video", "audio", "track", "input":
				if s, ok := attrs["src"]; ok {
					if u, perr := url.Parse(strings.TrimSpace(s)); perr == nil && (u.Host != "" || strings.HasPrefix(strings.TrimSpace(s), "//")) && u.Scheme != "data" {
						out = append(out, "an <"+n.Data+"> from another origin: "+s)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out, scripts, nil
}

// cssViolations judges one built stylesheet: nothing may load from another origin (an @import or a url() with a host).
func cssViolations(name, css string) []string {
	var out []string
	low := strings.ToLower(css)
	for _, marker := range []string{"@import", "url("} {
		for i := 0; ; {
			j := strings.Index(low[i:], marker)
			if j < 0 {
				break
			}
			rest := strings.TrimLeft(css[i+j+len(marker):], " \t\r\n'\"")
			if strings.HasPrefix(strings.ToLower(rest), "http:") || strings.HasPrefix(strings.ToLower(rest), "https:") || strings.HasPrefix(rest, "//") {
				out = append(out, name+": a "+marker+" from another origin")
			}
			i += j + len(marker)
		}
	}
	return out
}

func TestBuiltApp_TheCheckerIsRedOnEveryViolationAndGreenOnTheShapeViteWrites(t *testing.T) {
	good, scripts, err := policyViolations(fixtureViteIndex)
	if err != nil || len(good) != 0 || scripts != 1 {
		t.Fatalf("the control (the shape Vite writes) = %v, %d scripts, %v", good, scripts, err)
	}
	page := func(head, body string) string {
		return `<!doctype html><html><head>` + head + `</head><body>` + body + `</body></html>`
	}
	for _, c := range []struct{ name, page, want string }{
		{"an inline script", page(`<script type="module">alert(1)</script>`, ""), "an inline script"},
		{"a script with no src", page(`<script type="module"></script>`, ""), "a <script> with no src"},
		{"a script from another origin", page(`<script src="https://cdn.example.test/x.js"></script>`, ""), "a script from another origin"},
		{"a protocol-relative script", page(`<script src="//cdn.example.test/x.js"></script>`, ""), "a script from another origin"},
		{"an inline event handler", page(`<script src="/a.js"></script>`, `<button onclick="x()">x</button>`), "an inline event handler"},
		{"a javascript: address", page(`<script src="/a.js"></script>`, `<a href="javascript:void(0)">x</a>`), "a javascript: address"},
		{"a stylesheet from another origin", page(`<script src="/a.js"></script><link rel="stylesheet" href="https://fonts.example.test/x.css">`, ""), "from another origin"},
		{"a modulepreload from another origin", page(`<script src="/a.js"></script><link rel="modulepreload" href="//cdn.example.test/y.js">`, ""), "from another origin"},
		{"a frame written into the page", page(`<script src="/a.js"></script>`, `<iframe src="/x"></iframe>`), "<iframe> in the page"},
		{"a base element", page(`<base href="https://evil.example.test/"><script src="/a.js"></script>`, ""), "a <base>"},
		{"a meta refresh", page(`<meta http-equiv="refresh" content="0;url=https://evil.example.test"><script src="/a.js"></script>`, ""), "a <meta http-equiv=refresh>"},
		{"a form to another origin", page(`<script src="/a.js"></script>`, `<form action="https://evil.example.test/x"></form>`), "a form that posts to another origin"},
		{"an image from another origin", page(`<script src="/a.js"></script>`, `<img src="https://tracker.example.test/p.gif">`), "an <img> from another origin"},
	} {
		got, _, err := policyViolations(c.page)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		found := false
		for _, g := range got {
			found = found || strings.Contains(g, c.want)
		}
		if !found {
			t.Errorf("%s: the checker reported %v, want it to say %q", c.name, got, c.want)
		}
	}
	// a page with no script at all is no app: zero scripts is how the real-directory half refuses an empty subject
	if _, n, _ := policyViolations(page(`<title>x</title>`, "")); n != 0 {
		t.Fatalf("a page with no script counted %d scripts", n)
	}
	if got := cssViolations("a.css", `@import url("https://fonts.example.test/x.css"); @import "https://fonts.example.test/y.css"; .a{background:url(//cdn.example.test/p.png)} .b{background:url(data:image/png;base64,AA)} .c{background:url(/assets/p.png)}`); len(got) != 3 {
		t.Errorf("the CSS checker found %v, want the url() of the import, the bare import and the protocol-relative url() (and not the data: or the own path)", got)
	}
	if got := cssViolations("ok.css", `.a{color:red;background:url("/assets/x.svg")} @font-face{src:url(/assets/f.woff2)}`); len(got) != 0 {
		t.Errorf("a clean stylesheet was reported: %v", got)
	}
}

func TestBuiltApp_TheRealBuildHoldsNothingThePolicyRefuses(t *testing.T) {
	dir := os.Getenv("PLATFORM_WEB_DIR")
	if dir == "" {
		t.Log("PLATFORM_WEB_DIR is not set: the real build was NOT read here (the `web` workflow sets it to web/dist after the build and runs this test); the checker is proved by the fixtures of the test above")
		return
	}
	b, err := os.ReadFile(filepath.Join(dir, "index.html"))
	if err != nil {
		t.Fatalf("PLATFORM_WEB_DIR is set to a directory with no readable index.html: %v", err)
	}
	violations, scripts, err := policyViolations(string(b))
	if err != nil {
		t.Fatal(err)
	}
	if scripts < 1 {
		t.Fatal("the built index.html holds no script: it is not the app, and a check that looked at nothing must not pass")
	}
	// the stylesheets the page names, and every stylesheet under assets/
	var sheets []string
	_ = filepath.WalkDir(filepath.Join(dir, "assets"), func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() && strings.HasSuffix(p, ".css") {
			sheets = append(sheets, p)
		}
		return nil
	})
	if len(sheets) < 1 {
		t.Fatal("the build has no stylesheet under assets/")
	}
	for _, s := range sheets {
		css, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		violations = append(violations, cssViolations(filepath.Base(s), string(css))...)
	}
	sort.Strings(violations)
	if len(violations) != 0 {
		t.Fatalf("the built app holds what its Content-Security-Policy refuses:\n  %s", strings.Join(violations, "\n  "))
	}
	t.Logf("the built index.html holds %d script(s), all of this origin, no inline script, no handler, no foreign address; %d stylesheet(s) load nothing from another origin. NOT CHECKED: the bodies of the scripts (web/scripts/check-csp.mjs), what a browser does with the policy (the Playwright suite)", scripts, len(sheets))
}
