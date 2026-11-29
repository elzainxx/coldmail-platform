// Package clientip says which network address a request came from, for the things that count requests per address (the rate limits of internal/ratelimit, the attempt limit of internal/session).
//
// THE RULE (Phase 8, chunk B4). Behind a reverse proxy the connection's own address is the proxy's, so counting by it puts every client in one bucket: one attacker then locks everybody out. The
// address a proxy puts in `X-Forwarded-For` is the real client's, but a header is whatever the sender wrote, so it is believed ONLY from a peer that the operator named (PLATFORM_TRUSTED_PROXIES,
// the same list that decides whose `X-Request-Id` is believed), and then only as far as the chain of proxies goes:
//
//   - the peer is not trusted: the answer is the peer's address and every forwarded header is ignored. A caller cannot choose its own bucket by sending one.
//   - the peer is trusted: the header's entries are read from the RIGHT (the end a trusted proxy appended to) and every entry that is itself a trusted proxy is stepped over; the first entry that
//     is not one is the client. An entry to the left of it is never read: it is what the client said about itself, or what an earlier hop was told. When every entry is trusted the leftmost is
//     the answer. An entry that is not an address stops the walk and the answer is the hop to its right (the last address a trusted proxy vouched for).
//
// Only `X-Forwarded-For` is read: not `Forwarded`, `X-Real-IP`, `True-Client-IP` or any other spelling, so a deployment that wants one of those says so in a future dial, and a header this
// package does not read can never choose a bucket. A request with no readable peer address is the key `unknown`.
//
// THE KEY. Key is the address as a bucket's name: an IPv4 address as it is, an IPv4-mapped IPv6 address as the IPv4 one, any other IPv6 address as its /64 (one subscriber is given a /64 or more, so
// counting single addresses would let one client use 2^64 buckets), a zone dropped.
package clientip

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Unknown is the key of a request whose peer address cannot be read; every such request shares one bucket.
const Unknown = "unknown"

// Header is the one forwarded header this package reads.
const Header = "X-Forwarded-For"

// maxEntries bounds how many entries of the header are looked at, counted from the right: a header of ten thousand commas costs the same as a header of thirty-two entries.
const maxEntries = 32

// Resolver finds the client address of a request given the proxies it trusts. The zero value trusts nobody. It is immutable and safe for concurrent use.
type Resolver struct {
	trusted []netip.Prefix
}

// New returns a Resolver that believes X-Forwarded-For from the given peers (and steps over them inside the header). The prefixes are used as given; an IPv4-mapped IPv6 prefix is not expected
// (config.ParseTrustedProxies unmaps them).
func New(trusted []netip.Prefix) *Resolver {
	return &Resolver{trusted: append([]netip.Prefix(nil), trusted...)}
}

// Trusts says whether the address is one of the trusted proxies.
func (c *Resolver) Trusts(a netip.Addr) bool {
	if c == nil {
		return false
	}
	a = a.Unmap().WithZone("")
	for _, p := range c.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Addr is the client's address (unmapped, no zone). ok is false when the connection's own address cannot be read.
func (c *Resolver) Addr(r *http.Request) (addr netip.Addr, ok bool) {
	peer, ok := peerOf(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	if c == nil || len(c.trusted) == 0 || !c.Trusts(peer) {
		return peer, true
	}
	return c.walk(peer, r.Header.Values(Header)), true
}

// walk reads the forwarded entries from the right, starting from a trusted peer.
func (c *Resolver) walk(peer netip.Addr, lines []string) netip.Addr {
	if len(lines) == 0 {
		return peer
	}
	entries := make([]string, 0, 8)
	for _, l := range lines {
		for _, e := range strings.Split(l, ",") {
			entries = append(entries, strings.TrimSpace(e))
		}
	}
	best := peer // the last address a trusted hop vouched for
	for i, n := len(entries)-1, 0; i >= 0 && n < maxEntries; i, n = i-1, n+1 {
		a, ok := parseEntry(entries[i])
		if !ok {
			return best
		}
		if !c.Trusts(a) {
			return a
		}
		best = a
	}
	return best
}

// Key is Addr as a bucket's name (see the package comment).
func (c *Resolver) Key(r *http.Request) string {
	a, ok := c.Addr(r)
	if !ok {
		return Unknown
	}
	return keyOf(a)
}

// PeerKey is the key of a connection's own address as net/http gives it (RemoteAddr), whatever any header says: the key of a deployment that trusts no proxy.
func PeerKey(remote string) string {
	a, ok := peerOf(remote)
	if !ok {
		return Unknown
	}
	return keyOf(a)
}

func keyOf(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	if a.Is6() {
		if p, err := a.Prefix(64); err == nil {
			return p.String()
		}
		return Unknown
	}
	return a.String()
}

// peerOf reads a RemoteAddr ("ip:port", "[ip6]:port" or a bare address).
func peerOf(remote string) (netip.Addr, bool) {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	if i := strings.IndexByte(host, '%'); i >= 0 { // a zone
		host = host[:i]
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// parseEntry reads one entry of the header: an address, optionally in brackets or followed by a port, no zone.
func parseEntry(s string) (netip.Addr, bool) {
	if s == "" || len(s) > 64 {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().WithZone(""), a.Zone() == ""
	}
	if ap, err := netip.ParseAddrPort(s); err == nil { // "192.0.2.1:4000" or "[2001:db8::1]:4000"
		return ap.Addr().Unmap().WithZone(""), ap.Addr().Zone() == ""
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") { // "[2001:db8::1]"
		if a, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil && a.Zone() == "" {
			return a.Unmap(), true
		}
	}
	return netip.Addr{}, false
}
