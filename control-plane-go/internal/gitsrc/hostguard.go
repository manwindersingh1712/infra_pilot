package gitsrc

// SSRF guard for repository hosts (CTO-4 ruling, backlog FS-6 SSRF part).
// The worker resolves the repo host once, refuses it when any address is not
// public, and pins git to the checked address (http.curloptResolve), so a
// rebinding DNS answer cannot move the clone to an internal address. The API
// refuses literal IPs and localhost names without any DNS lookup.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ErrHostForbidden means the repo host is, or resolves to, an address that is
// not public (or the host is not a plain DNS name). The message never names
// the resolved address.
var ErrHostForbidden = errors.New("repository host is not allowed")

// HostForbiddenError is ErrHostForbidden for a host that resolved to a
// forbidden address (none when the answer was empty). Its message is the
// fixed ErrHostForbidden text and it has no Unwrap: Temporal serialises an
// error chain into the tenant-visible failure. Addr is for the worker log
// only (STAFF-7: an operator can see why, e.g. split-horizon DNS).
type HostForbiddenError struct{ Addr netip.Addr }

func (e *HostForbiddenError) Error() string        { return ErrHostForbidden.Error() }
func (e *HostForbiddenError) Is(target error) bool { return target == ErrHostForbidden }

// ResolveTimeout bounds the DNS lookup of the repo host.
const ResolveTimeout = 5 * time.Second

// Resolver is the part of *net.Resolver the guard uses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ResolveError is a DNS failure (retryable). Its message is fixed: the
// resolver's own error can name the worker's DNS server. It deliberately has
// no Unwrap: Temporal serialises an error's cause chain into the failure,
// which Task 7 makes tenant-visible. Err is for the worker's own log only.
// NotFound is set for an authoritative NXDOMAIN (*net.DNSError IsNotFound,
// not temporary, not a timeout; Task 6a STAFF-2): retrying cannot help, so
// BuildImage fails non-retryable repo_unreachable. SERVFAIL and timeouts
// leave it false (retryable).
type ResolveError struct {
	Err      error
	NotFound bool
}

func (e *ResolveError) Error() string { return "could not resolve the repository host" }

// forbiddenPrefixes are the non-public ranges beyond what netip's predicates
// cover (loopback, unspecified, private, link-local, multicast are checked
// with those). Every address is Unmap()ed first.
var forbiddenPrefixes = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",       // "this network"
		"10.0.0.0/8",      // RFC 1918
		"100.64.0.0/10",   // CGNAT
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local, cloud metadata
		"172.16.0.0/12",   // RFC 1918
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"192.88.99.0/24",  // deprecated 6to4 relay anycast
		"192.168.0.0/16",  // RFC 1918
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved, includes broadcast 255.255.255.255
		"::/128",          // unspecified
		"::1/128",         // loopback
		"100::/64",        // discard
		"2001::/23",       // IETF special-purpose: Teredo, benchmarking, ORCHID
		"2001:db8::/32",   // documentation
		"3fff::/20",       // documentation (RFC 9637)
		"fc00::/7",        // ULA
		"fe80::/10",       // link-local
		"fec0::/10",       // deprecated site-local
		"ff00::/8",        // multicast
	} {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	// globalUnicast6 is the only IPv6 space allowed (besides the well-known
	// NAT64 prefix with a public embedded IPv4): IPv6 is an allow-list
	// (SEC-3/STAFF-9), with forbiddenPrefixes as the exceptions inside it.
	globalUnicast6 = netip.MustParsePrefix("2000::/3")
	sixToFour      = netip.MustParsePrefix("2002::/16")
)

// ForbiddenAddr reports whether ip is not a public unicast address: loopback,
// unspecified, 0.0.0.0/8, RFC 1918, CGNAT, link-local (metadata included),
// ULA, multicast, broadcast and other reserved ranges, and the IPv4-mapped,
// IPv4-compatible, NAT64 and 6to4 forms of the IPv4 ones. IPv6 is an
// allow-list: only 2000::/3 (minus the special ranges in it) and the
// well-known NAT64 prefix with a public embedded IPv4 pass.
func ForbiddenAddr(ip netip.Addr) bool {
	if !ip.IsValid() {
		return true
	}
	ip = ip.WithZone("").Unmap()
	if ip.Is6() {
		b := ip.As16()
		// IPv4-compatible ::a.b.c.d (deprecated; :: and ::1 fall in 0.0.0.0/8).
		if isZero(b[:12]) {
			return ForbiddenAddr(netip.AddrFrom4([4]byte(b[12:16])))
		}
		// Well-known NAT64: allowed exactly when the embedded IPv4 is.
		if nat64Prefix.Contains(ip) {
			return ForbiddenAddr(netip.AddrFrom4([4]byte(b[12:16])))
		}
		// Everything outside 2000::/3: ULA, link-local, multicast, SIIT
		// ::ffff:0:0:0/96, local-use NAT64 64:ff9b:1::/48, SRv6 5f00::/16,
		// unassigned space.
		if !globalUnicast6.Contains(ip) {
			return true
		}
		if sixToFour.Contains(ip) && ForbiddenAddr(netip.AddrFrom4([4]byte(b[2:6]))) {
			return true
		}
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsPrivate() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, p := range forbiddenPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func isZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// repoHost parses rawURL (https only) and returns its host exactly as written
// (git and curl see that text, so the pin must match it) and its port.
// A host that is not a plain DNS name or IP literal is ErrHostForbidden.
func repoHost(rawURL string) (string, int, error) {
	// ValidRepoURL first (printable ASCII, https, one '@', ...), so a caller
	// of ResolveRepoHost that skipped it is still covered.
	if err := ValidRepoURL(rawURL); err != nil {
		return "", 0, err
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", 0, invalid("repo url", "is not parseable")
	}
	if u.Scheme != "https" || u.Opaque != "" {
		return "", 0, invalid("repo url", "must be an https URL with a host")
	}
	port := 443
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", 0, invalid("repo url", "has an invalid port")
		}
		port = n
	}
	host := u.Hostname()
	if host == "" {
		return "", 0, invalid("repo url", "must be an https URL with a host")
	}
	// url.Parse decodes %-escapes in the host; git passes the raw text to
	// curl. Refuse any escape so the checked name is the name git uses.
	if strings.Contains(u.Host, "%") {
		return "", 0, ErrHostForbidden
	}
	return host, port, nil
}

// hostIsLiteralOrLocal reports whether host is an IP literal (including the
// numeric forms getaddrinfo/inet_aton accept, such as 127.1 or 0x7f.1, and
// any host whose last label is numeric), a localhost name, ends in a dot, or
// contains characters outside a DNS name.
func hostIsLiteralOrLocal(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if strings.HasSuffix(host, ".") || strings.HasPrefix(host, ".") || strings.Contains(host, "..") {
		return true
	}
	for _, c := range host {
		if !isHostChar(c) {
			return true
		}
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || lower == "localhost.localdomain" {
		return true
	}
	labels := strings.Split(lower, ".")
	last := labels[len(labels)-1]
	return isNumericLabel(last)
}

// isNumericLabel matches the IPv4 number forms (decimal, 0x hex, octal):
// WHATWG URL parsing and inet_aton read a host ending in one as an address.
func isNumericLabel(s string) bool {
	if s == "" {
		return false
	}
	if h, ok := strings.CutPrefix(s, "0x"); ok {
		for _, c := range h {
			if !isHexDigit(c) {
				return false
			}
		}
		return true
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func isHostChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_'
}

func isHexDigit(c rune) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }

// LiteralHostForbidden is the API-side check (no DNS): true when the repo
// URL's host is an IP literal (any address), a localhost name (any case,
// *.localhost), ends in a dot, or is not a plain DNS name. An unparseable
// URL is false here: ValidRepoURL reports it.
func LiteralHostForbidden(rawURL string) bool {
	host, _, err := repoHost(rawURL)
	if errors.Is(err, ErrHostForbidden) {
		return true
	}
	if err != nil {
		return false
	}
	return hostIsLiteralOrLocal(host)
}

// ResolveRepoHost resolves the repo URL's host (bounded by ResolveTimeout)
// and returns the host as written, the port (443 by default) and the address
// git must connect to. Errors:
//   - ErrHostForbidden: any returned address is not public, none is
//     returned, or the host is a literal IP that is not public, a localhost
//     name or not a plain DNS name (no lookup is made for those);
//   - ErrInvalid: the URL is not https or has a bad port;
//   - *ResolveError: the lookup failed (retryable);
//   - the caller's ctx error when ctx ends first.
//
// The address returned is the first IPv4 one when there is any (the Docker
// bridge networks the worker runs on have no IPv6 route by default), else
// the first one.
func ResolveRepoHost(ctx context.Context, r Resolver, rawURL string) (string, int, netip.Addr, error) {
	host, port, err := repoHost(rawURL)
	if err != nil {
		return "", 0, netip.Addr{}, err
	}
	// The same rule as the API: a literal IP (public or not) has nothing to
	// pin and the API never stores one; a localhost name needs no lookup.
	if hostIsLiteralOrLocal(host) {
		return "", 0, netip.Addr{}, ErrHostForbidden
	}
	lctx, cancel := context.WithTimeout(ctx, ResolveTimeout)
	defer cancel()
	addrs, err := r.LookupNetIP(lctx, "ip", host)
	if err != nil {
		if ctx.Err() != nil {
			return "", 0, netip.Addr{}, ctx.Err()
		}
		var de *net.DNSError
		notFound := errors.As(err, &de) && de.IsNotFound && !de.IsTemporary && !de.IsTimeout
		return "", 0, netip.Addr{}, &ResolveError{Err: err, NotFound: notFound}
	}
	if len(addrs) == 0 {
		return "", 0, netip.Addr{}, &HostForbiddenError{}
	}
	var pick netip.Addr
	for _, a := range addrs {
		if ForbiddenAddr(a) {
			return "", 0, netip.Addr{}, &HostForbiddenError{Addr: a}
		}
		a = a.WithZone("").Unmap()
		if !pick.IsValid() || (!pick.Is4() && a.Is4()) {
			pick = a
		}
	}
	return host, port, pick, nil
}

// CurlResolve formats the http.curloptResolve value that pins host:port to
// ip (IPv6 in brackets).
func CurlResolve(host string, port int, ip netip.Addr) string {
	addr := ip.String()
	if ip.Is6() {
		addr = "[" + addr + "]"
	}
	return fmt.Sprintf("%s:%d:%s", host, port, addr)
}
