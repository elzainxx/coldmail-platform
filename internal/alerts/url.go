package alerts

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// WHICH ADDRESS MAY RECEIVE ALERTS (decision of Phase 8, chunk A4/B2; Docs/alerts.md, "The address"). The webhook address is an operator's setting and a secret of a kind (many receivers put a token in the
// path or the query), so it is judged once, at start-up, by these rules, and the error that says why NEVER holds any part of the value:
//
//   - 1 to MaxURLBytes bytes of printable ASCII (no space, no control character, nothing outside ASCII: a non-ASCII host is written in its punycode form);
//   - `https` with any host name or address; or `http`, but only where the traffic cannot leave the operator's own network: a loopback or private or link-local ADDRESS LITERAL (127.0.0.0/8, ::1, 10/8,
//     172.16/12, 192.168/16, fc00::/7, 169.254/16, fe80::/10), the name `localhost` or a name ending `.localhost`, `.test`, `.internal` or `.local`, or a SINGLE-LABEL name (a compose or cluster service such as
//     `alerts-sink`, which must start with a letter: a bare number is an address to some resolvers). Any other host over `http` (a public address or a public domain name) is refused: an alert would cross the open internet in the clear;
//   - no user name or password in the address (`https://user:pass@host/`): a credential in a URL ends up in logs and in proxies. Put a token in the path or the query, or sign the body (PLATFORM_ALERT_WEBHOOK_SECRET);
//   - a host, an optional port (1 to 65535), an optional path and query, NO fragment, and not an unspecified (0.0.0.0, ::) or multicast address.
//
// Not checked here (said, not hidden): that the name resolves, to where, or that the receiver is the one the operator meant. The address is the operator's own, never a user's, so there is no request forgery to
// stop: the platform calls exactly what it was given, follows no redirect and reads at most 4 KiB of the answer.

// MaxURLBytes is the longest webhook address accepted.
const MaxURLBytes = 2048

// The refusals of ParseWebhookURL. Each is a fixed sentence: none holds the value it refused.
var (
	ErrURLEmpty       = errors.New("the webhook address is empty")
	ErrURLTooLong     = errors.New("the webhook address is longer than 2048 bytes")
	ErrURLCharacters  = errors.New("the webhook address must be printable ASCII with no space")
	ErrURLSyntax      = errors.New("the webhook address is not a URL with a host")
	ErrURLScheme      = errors.New("the webhook address must start with https:// (or http:// on a private network)")
	ErrURLCredentials = errors.New("the webhook address must not carry a user name or password (put a token in the path, or sign the body)")
	ErrURLFragment    = errors.New("the webhook address must not have a fragment")
	ErrURLPort        = errors.New("the webhook address has a port outside 1 to 65535")
	ErrURLHost        = errors.New("the webhook address names an address no alert can be sent to (unspecified or multicast)")
	ErrURLPlainHTTP   = errors.New("http is allowed only for a loopback, private or link-local address, localhost, a name ending .test .internal .local or .localhost, or a one-word service name: use https")
)

// ParseWebhookURL judges raw by the rules above and returns the parsed address. The error is one of the Err values: never text of raw.
func ParseWebhookURL(raw string) (*url.URL, error) {
	switch {
	case raw == "":
		return nil, ErrURLEmpty
	case len(raw) > MaxURLBytes:
		return nil, ErrURLTooLong
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] <= 0x20 || raw[i] >= 0x7f {
			return nil, ErrURLCharacters
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" {
		return nil, ErrURLSyntax
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, ErrURLScheme
	}
	if u.User != nil {
		return nil, ErrURLCredentials
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return nil, ErrURLFragment
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return nil, ErrURLPort
		}
	} else if strings.HasSuffix(u.Host, ":") { // "host:" with an empty port
		return nil, ErrURLSyntax
	}
	host := u.Hostname()
	addr, isAddr := parseHostAddr(host)
	if !isAddr && strings.ContainsAny(host, ":%") { // an IPv6 address with a zone, or something that is neither an address nor a name: never taken for a one-word service name
		return nil, ErrURLSyntax
	}
	if isAddr && (addr.IsUnspecified() || addr.IsMulticast()) {
		return nil, ErrURLHost
	}
	if u.Scheme == "http" && !privateHost(host, addr, isAddr) {
		return nil, ErrURLPlainHTTP
	}
	return u, nil
}

// parseHostAddr reads host as an address literal. A zone ("fe80::1%25eth0") is not accepted: it names an interface of one machine and means nothing to a receiver.
func parseHostAddr(host string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(host)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

// privateHost reports whether an `http` address to host stays inside the operator's network (see the rules at the top of this file).
func privateHost(host string, addr netip.Addr, isAddr bool) bool {
	if isAddr {
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast()
	}
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "" {
		return false
	}
	if !strings.Contains(name, ".") { // a single-label name: a compose service, a cluster service, localhost. It must start with a letter: a bare number ("134744072") is an address in some resolvers' eyes
		return name[0] >= 'a' && name[0] <= 'z'
	}
	for _, suffix := range []string{".localhost", ".test", ".internal", ".local"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// HostOf is the host (with its port, if any) of an address that passed ParseWebhookURL: the one part of it that may be written to a log.
func HostOf(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Host
}
