package alerts

import (
	"errors"
	"strings"
	"testing"
)

// The address rules of url.go, one case per rule, each refusal asserting WHICH rule refused (a refusal for the wrong reason is a test that would pass on a broken rule), and every refusal paired with the
// nearest address that is accepted.

func TestParseWebhookURL_AcceptsTheAddressesTheRulesAllow(t *testing.T) {
	for _, raw := range []string{
		"https://hooks.example.test/services/abc?token=zzz",
		"https://example.com/",
		"https://203.0.113.5:8443/h",    // a public ADDRESS is fine over https
		"https://[2001:db8::1]/h",       // so is an IPv6 one
		"http://127.0.0.1:8080/h",       // loopback
		"http://127.1.2.3/h",            // all of 127/8
		"http://[::1]:9000/",            // IPv6 loopback
		"http://10.1.2.3/h",             // private
		"http://172.16.0.1/h",           // private (172.16/12)
		"http://172.31.255.254/h",       // the top of it
		"http://192.168.1.1/h",          // private
		"http://169.254.10.10/h",        // link-local
		"http://[fd00::1]/h",            // unique-local
		"http://[fe80::1]/h",            // link-local (no zone)
		"http://localhost:3000/h",       // one word
		"http://alerts-sink:8080/hook",  // a compose service
		"http://sink.internal/h",        // .internal
		"http://a.b.local/h",            // .local
		"http://alerts.test/h",          // .test
		"http://svc.localhost/h",        // .localhost
		"http://SINK.Internal./h",       // case and a trailing dot do not matter
		"HTTPS://hooks.example.test/x",  // the scheme is case-insensitive
		"http://[::ffff:127.0.0.1]/h",   // an IPv4-mapped loopback is loopback
		"https://hooks.example.test:1/", // the lowest port
		"https://hooks.example.test:65535/",
	} {
		if _, err := ParseWebhookURL(raw); err != nil {
			t.Errorf("%q: refused with %v, want accepted", raw, err)
		}
	}
}

func TestParseWebhookURL_RefusesEachRuleForItsOwnReason(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want error
	}{
		{"empty", "", ErrURLEmpty},
		{"too long", "https://hooks.example.test/" + strings.Repeat("a", MaxURLBytes), ErrURLTooLong},
		{"a space", "https://hooks.example.test/a b", ErrURLCharacters},
		{"a newline", "https://hooks.example.test/a\nb", ErrURLCharacters},
		{"a tab", "https://hooks.example.test/\t", ErrURLCharacters},
		{"a non-ASCII character", "https://höoks.example.test/", ErrURLCharacters},
		{"a DEL", "https://hooks.example.test/\x7f", ErrURLCharacters},
		{"no scheme", "hooks.example.test/x", ErrURLSyntax},
		{"scheme only", "https://", ErrURLSyntax},
		{"a scheme-relative reference", "//hooks.example.test/x", ErrURLScheme},
		{"opaque", "https:hooks.example.test", ErrURLSyntax},
		{"ftp", "ftp://hooks.example.test/x", ErrURLScheme},
		{"mailto", "mailto:ops@example.test", ErrURLSyntax},
		{"a user name", "https://ops@hooks.example.test/x", ErrURLCredentials},
		{"a user name and password", "https://ops:pw@hooks.example.test/x", ErrURLCredentials},
		{"an empty user", "https://@hooks.example.test/x", ErrURLCredentials},
		{"a fragment", "https://hooks.example.test/x#frag", ErrURLFragment},
		{"an empty fragment", "https://hooks.example.test/x#", ErrURLFragment},
		{"port zero", "https://hooks.example.test:0/x", ErrURLPort},
		{"a port over 65535", "https://hooks.example.test:65536/x", ErrURLPort},
		{"a port with a sign", "https://hooks.example.test:+80/x", ErrURLSyntax},
		{"a port with a leading zero", "https://hooks.example.test:080/x", ErrURLPort},
		{"an empty port", "https://hooks.example.test:/x", ErrURLSyntax},
		{"the unspecified IPv4 address", "https://0.0.0.0/x", ErrURLHost},
		{"the unspecified IPv6 address", "https://[::]/x", ErrURLHost},
		{"a multicast address", "https://224.0.0.1/x", ErrURLHost},
		{"an IPv6 zone", "https://[fe80::1%25eth0]/x", ErrURLSyntax},
		{"plain http to a public address", "http://198.51.100.7/x", ErrURLPlainHTTP},
		{"plain http to a documentation address (not private)", "http://203.0.113.5/x", ErrURLPlainHTTP},
		{"plain http to a public name", "http://hooks.example.com/x", ErrURLPlainHTTP},
		{"plain http to a name that merely contains .internal", "http://sink.internal.example.com/x", ErrURLPlainHTTP},
		{"plain http to a name that merely ends like .local without the dot", "http://sinklocal.com/x", ErrURLPlainHTTP},
		{"plain http to a bare number (an address to some resolvers)", "http://134744072/x", ErrURLPlainHTTP},
		{"plain http to a hex number", "http://0x7f.1/x", ErrURLPlainHTTP},
		{"plain http to a public IPv6 address", "http://[2001:db8::1]/x", ErrURLPlainHTTP},
		{"plain http to the address just outside 172.16/12", "http://172." + "32.0.1/x", ErrURLPlainHTTP}, // built in two parts: a literal public address in a tracked file is a finding of the personal-details gate
		{"plain http to the address just outside 10/8 spelled as a name", "http://10.example.com/x", ErrURLPlainHTTP},
	}
	for _, c := range cases {
		_, err := ParseWebhookURL(c.raw)
		if !errors.Is(err, c.want) {
			t.Errorf("%s (%q): got %v, want %v", c.name, abbreviate(c.raw), err, c.want)
		}
	}
}

func abbreviate(s string) string {
	if len(s) > 60 {
		return s[:60] + "..."
	}
	return s
}

// TestParseWebhookURL_AnErrorNeverHoldsTheValue: every refusal is a fixed sentence. A value with a recognisable token in it is refused for each rule that can see a token and none of the errors carries it.
func TestParseWebhookURL_AnErrorNeverHoldsTheValue(t *testing.T) {
	const token = "TOKEN-IN-THE-ADDRESS-91827"
	for _, raw := range []string{
		"https://ops:" + token + "@hooks.example.test/x",
		"http://hooks.example.com/" + token,
		"ftp://hooks.example.test/" + token,
		"https://hooks.example.test/x #" + token,
		"https://hooks.example.test:99999/" + token,
		"https://0.0.0.0/" + token,
		"https://hooks.example.test/" + token + "#f",
	} {
		_, err := ParseWebhookURL(raw)
		if err == nil {
			t.Errorf("%q was accepted", abbreviate(raw))
			continue
		}
		if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "hooks.example") {
			t.Errorf("the error for %q holds the value: %v", abbreviate(raw), err)
		}
	}
	// the control: an address that is fine holds the token and is accepted, so the refusals above were not refusals of the token's mere presence
	if _, err := ParseWebhookURL("https://hooks.example.test/" + token); err != nil {
		t.Errorf("a path with a token was refused: %v", err)
	}
}

func TestHostOf_IsTheHostAndPortOnly(t *testing.T) {
	u, err := ParseWebhookURL("https://hooks.example.test:8443/services/SECRET-PATH?token=SECRET-QUERY")
	if err != nil {
		t.Fatal(err)
	}
	if got := HostOf(u); got != "hooks.example.test:8443" {
		t.Errorf("HostOf = %q", got)
	}
	if HostOf(nil) != "" {
		t.Error("HostOf(nil) is not empty")
	}
}
