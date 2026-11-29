package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func prefixes(t *testing.T, ss ...string) []netip.Prefix {
	t.Helper()
	var out []netip.Prefix
	for _, s := range ss {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func req(remote string, xff ...string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remote
	for _, v := range xff {
		r.Header.Add(Header, v)
	}
	return r
}

// The proxy the tests trust: 10.1.0.0/16 (a Docker network), and 10.9.9.9 as a second hop (a CDN in front of the proxy).
func resolver(t *testing.T) *Resolver { return New(prefixes(t, "10.1.0.0/16", "10.9.9.9/32")) }

func TestAddr_AnUntrustedPeerChoosesNothing(t *testing.T) {
	c := resolver(t)
	// an attacker connecting directly sends a forged header: the bucket is the attacker's own address, whatever the header says
	r := req("203.0.113.7:5000", "198.51.100.99")
	if got := c.Key(r); got != "203.0.113.7" {
		t.Fatalf("an untrusted peer's forged X-Forwarded-For chose the key %q", got)
	}
	// the control: the SAME header from a trusted peer is believed, so the assertion above is about trust and not about the header being unreadable
	r = req("10.1.0.5:5000", "198.51.100.99")
	if got := c.Key(r); got != "198.51.100.99" {
		t.Fatalf("a trusted peer's header was not believed: %q", got)
	}
	// a resolver that trusts nobody ignores the header from everybody, the trusted address included
	if got := New(nil).Key(req("10.1.0.5:5000", "198.51.100.99")); got != "10.1.0.5" {
		t.Fatalf("a resolver with no trusted proxy read the header: %q", got)
	}
	var nilResolver *Resolver
	if got := nilResolver.Key(req("10.1.0.5:5000", "198.51.100.99")); got != "10.1.0.5" {
		t.Fatalf("a nil resolver read the header: %q", got)
	}
}

func TestAddr_TheEntriesAreReadFromTheRightAndTrustedHopsAreSteppedOver(t *testing.T) {
	c := resolver(t)
	for name, tc := range map[string]struct {
		remote string
		xff    []string
		want   string
	}{
		"one entry (what Caddy sends)":                     {"10.1.0.5:1", []string{"198.51.100.20"}, "198.51.100.20"},
		"the client lied: the proxy appended the truth":    {"10.1.0.5:1", []string{"203.0.113.4, 198.51.100.20"}, "198.51.100.20"},
		"a trusted hop in the chain is stepped over":       {"10.1.0.5:1", []string{"198.51.100.20, 10.9.9.9"}, "198.51.100.20"},
		"two header lines are one list":                    {"10.1.0.5:1", []string{"203.0.113.4", "198.51.100.20"}, "198.51.100.20"},
		"every entry trusted: the leftmost":                {"10.1.0.5:1", []string{"10.1.0.7, 10.9.9.9"}, "10.1.0.7"},
		"no header: the peer":                              {"10.1.0.5:1", nil, "10.1.0.5"},
		"garbage entry stops the walk at the last vouched": {"10.1.0.5:1", []string{"198.51.100.20, not-an-address"}, "10.1.0.5"},
		"a port on the entry":                              {"10.1.0.5:1", []string{"198.51.100.20:4433"}, "198.51.100.20"},
		"an IPv6 client is its /64":                        {"10.1.0.5:1", []string{"2001:db8:1:2:3:4:5:6"}, "2001:db8:1:2::/64"},
		"a bracketed IPv6 entry":                           {"10.1.0.5:1", []string{"[2001:db8:1:2::9]"}, "2001:db8:1:2::/64"},
		"an IPv4-mapped entry is the IPv4 one":             {"10.1.0.5:1", []string{"::ffff:198.51.100.20"}, "198.51.100.20"},
		"an empty header value":                            {"10.1.0.5:1", []string{""}, "10.1.0.5"},
	} {
		if got := c.Key(req(tc.remote, tc.xff...)); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	// a header of thousands of entries costs a bounded walk and still answers
	many := strings.Repeat("10.1.0.7, ", 5000) + "198.51.100.20"
	if got := c.Key(req("10.1.0.5:1", many)); got != "198.51.100.20" {
		t.Errorf("a very long header: %q", got)
	}
	allTrusted := strings.Repeat("10.1.0.7, ", 5000) + "10.1.0.8"
	if got := c.Key(req("10.1.0.5:1", allTrusted)); got == "" {
		t.Errorf("a very long all-trusted header gave no key")
	}
}

func TestKey_APeerThatCannotBeReadIsOneBucketAndTheShapeOfAKeyIsTheClientNotTheConnection(t *testing.T) {
	c := New(nil)
	for _, remote := range []string{"", "garbage", "not an address:80"} {
		if got := c.Key(req(remote)); got != Unknown {
			t.Errorf("remote %q gave the key %q", remote, got)
		}
	}
	same := [][2]string{
		{"192.0.2.10:1", "192.0.2.10:65000"},                // the port is not part of the key
		{"[2001:db8:1:2::1]:1", "[2001:db8:1:2:ffff::9]:2"}, // an IPv6 address counts as its /64
		{"192.0.2.10:1", "[::ffff:192.0.2.10]:2"},           // an IPv4-mapped address is the IPv4 one
		{"[fe80::1%eth0]:1", "[fe80::2%eth1]:1"},            // a zone is not part of the key
	}
	for _, p := range same {
		if PeerKey(p[0]) != PeerKey(p[1]) || c.Key(req(p[0])) != PeerKey(p[0]) {
			t.Errorf("%q and %q should be one client: %q %q", p[0], p[1], PeerKey(p[0]), PeerKey(p[1]))
		}
	}
	diff := [][2]string{
		{"192.0.2.10:1", "192.0.2.11:1"},
		{"[2001:db8:1:2::1]:1", "[2001:db8:1:3::1]:1"}, // another /64
		{"[2001:db8:1:2::1]:1", "192.0.2.10:1"},
	}
	for _, p := range diff {
		if PeerKey(p[0]) == PeerKey(p[1]) {
			t.Errorf("%q and %q share the key %q", p[0], p[1], PeerKey(p[0]))
		}
	}
	if PeerKey("garbage") != Unknown {
		t.Error("a peer that cannot be read is not the unknown key")
	}
}

func TestTrusts_RangesAndMappedAddresses(t *testing.T) {
	c := resolver(t)
	for addr, want := range map[string]bool{
		"10.1.2.3": true, "10.2.0.1": false, "10.9.9.9": true, "10.9.9.8": false, "::ffff:10.1.0.5": true, "2001:db8::1": false,
	} {
		if got := c.Trusts(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Trusts(%s) = %v, want %v", addr, got, want)
		}
	}
}
