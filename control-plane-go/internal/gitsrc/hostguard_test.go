package gitsrc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestForbiddenAddr(t *testing.T) {
	forbidden := []string{
		"127.0.0.1", "127.255.255.254", "0.0.0.0", "0.1.2.3", "10.0.0.5", "172.16.0.1", "172.31.255.255",
		"192.168.1.1", "100.64.0.1", "100.127.255.255", "169.254.169.254", "169.254.0.1",
		"224.0.0.1", "239.255.255.250", "255.255.255.255", "240.0.0.1", "192.0.0.8", "192.0.2.1",
		"198.18.0.1", "198.51.100.7", "203.0.113.9",
		"::", "::1", "fe80::1", "fe80::1%en0", "fc00::1", "fd12:3456::1", "ff02::1", "fec0::1",
		"2001:db8::1", "100::1", "2001:0:4136:e378::1",
		// IPv4-mapped, IPv4-compatible, NAT64 and 6to4 forms.
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:10.0.0.5", "::ffff:0.0.0.0", "::ffff:100.64.0.1", "::ffff:255.255.255.255", "::ffff:198.18.0.1",
		"::127.0.0.1", "::a9fe:a9fe", "64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe", "2002:7f00:1::1", "2002:a9fe:a9fe::",
		// SEC-3/STAFF-9: IPv6 outside 2000::/3 (SIIT ::ffff:0:0:0/96, local-use
		// NAT64 64:ff9b:1::/48, SRv6 5f00::/16, anything else), the IETF
		// special block 2001::/23, 3fff::/20, and 192.88.99.0/24.
		"::ffff:0:7f00:1", "::ffff:0:a9fe:a9fe", "64:ff9b:1::7f00:1", "64:ff9b:1:7f00:1::", "64:ff9b:1::808:808", "5f00::1",
		"4000::1", "1fff:ffff::1", "e000::1", "3fff::1", "2001:2::1", "2001:10::1", "2001:20::1", "2001:1ff:ffff::1", "192.88.99.1",
	}
	for _, s := range forbidden {
		if !ForbiddenAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s allowed, want forbidden", s)
		}
	}
	allowed := []string{"140.82.112.3", "8.8.8.8", "1.1.1.1", "100.128.0.1", "172.32.0.1",
		"2606:4700:4700::1111", "2a00:1450:4001:80b::200e", "::ffff:140.82.112.3", "64:ff9b::808:808", "2002:808:808::1",
		"2001:200::1", "2600::1", "3ffe:ffff::1", "2c0f:f248::1"}
	for _, s := range allowed {
		if ForbiddenAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s forbidden, want allowed", s)
		}
	}
	if !ForbiddenAddr(netip.Addr{}) {
		t.Error("the zero Addr must be forbidden")
	}
}

type fakeResolver struct {
	addrs []netip.Addr
	err   error
	calls []string
	sleep time.Duration
}

func (f *fakeResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	f.calls = append(f.calls, network+" "+host)
	if f.sleep > 0 {
		select {
		case <-time.After(f.sleep):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.addrs, f.err
}

func addrs(ss ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestResolveRepoHostPublic(t *testing.T) {
	r := &fakeResolver{addrs: addrs("2606:50c0:8000::153", "140.82.112.3")}
	host, port, ip, err := ResolveRepoHost(context.Background(), r, "https://tok@github.com/x/y.git")
	if err != nil {
		t.Fatal(err)
	}
	if host != "github.com" || port != 443 || ip != netip.MustParseAddr("140.82.112.3") {
		t.Fatalf("got %s %d %s, want github.com 443 and the IPv4 address", host, port, ip)
	}
	if len(r.calls) != 1 || r.calls[0] != "ip github.com" {
		t.Fatalf("calls = %v", r.calls)
	}
	if got := CurlResolve(host, port, ip); got != "github.com:443:140.82.112.3" {
		t.Fatalf("CurlResolve = %q", got)
	}

	// IPv6 only: bracketed in the pin; explicit port and host case kept as written.
	r = &fakeResolver{addrs: addrs("2606:50c0:8000::153")}
	host, port, ip, err = ResolveRepoHost(context.Background(), r, "https://GitLab.Example.com:8443/x/y.git")
	if err != nil {
		t.Fatal(err)
	}
	if got := CurlResolve(host, port, ip); got != "GitLab.Example.com:8443:[2606:50c0:8000::153]" {
		t.Fatalf("CurlResolve = %q", got)
	}

	// A mapped public address is pinned in its IPv4 form.
	r = &fakeResolver{addrs: addrs("::ffff:140.82.112.3")}
	if _, _, ip, err = ResolveRepoHost(context.Background(), r, "https://github.com/x"); err != nil || !ip.Is4() {
		t.Fatalf("ip = %s err = %v, want the unmapped IPv4", ip, err)
	}
}

func TestResolveRepoHostForbidden(t *testing.T) {
	cases := map[string][]netip.Addr{
		"private":             addrs("10.0.0.5"),
		"public plus private": addrs("140.82.112.3", "10.0.0.5"),
		"private first":       addrs("192.168.0.2", "140.82.112.3"),
		"metadata mapped":     addrs("::ffff:169.254.169.254"),
		"loopback v6":         addrs("::1"),
		"none":                nil,
	}
	for name, as := range cases {
		r := &fakeResolver{addrs: as}
		_, _, _, err := ResolveRepoHost(context.Background(), r, "https://evil.example/x.git")
		if !errors.Is(err, ErrHostForbidden) {
			t.Errorf("%s: err = %v, want ErrHostForbidden", name, err)
			continue
		}
		for _, a := range as {
			if strings.Contains(err.Error(), a.String()) || strings.Contains(err.Error(), a.Unmap().String()) {
				t.Errorf("%s: error %q names the address", name, err)
			}
		}
		if err.Error() != "repository host is not allowed" {
			t.Errorf("%s: message %q", name, err)
		}
		// STAFF-7: the refused address travels for the worker log only.
		var fe *HostForbiddenError
		if !errors.As(err, &fe) {
			t.Errorf("%s: not a HostForbiddenError: %T", name, err)
			continue
		}
		if len(as) == 0 {
			if fe.Addr.IsValid() {
				t.Errorf("%s: Addr = %s, want none", name, fe.Addr)
			}
		} else if !ForbiddenAddr(fe.Addr) || !slices.Contains(as, fe.Addr) {
			t.Errorf("%s: Addr = %s, want the forbidden answer", name, fe.Addr)
		}
		if errors.Unwrap(err) != nil {
			t.Errorf("%s: the address must not be in the error chain", name)
		}
	}
}

func TestResolveRepoHostRefusedWithoutLookup(t *testing.T) {
	for _, u := range []string{
		"https://127.0.0.1/x.git", "https://[::1]/x.git", "https://140.82.112.3/x.git", "https://[2606:4700::1111]/x.git",
		"https://localhost/x.git", "https://LOCALHOST/x.git", "https://localhost./x.git", "https://api.localhost/x.git",
		"https://localhost.localdomain/x", "https://github.com./x.git", "https://127.1/x", "https://0x7f.1/x",
		"https://2130706433/x", "https://foo.0x7f000001/x", "https://[fe80::1%25en0]/x",
		"https://a..b/x", "https://.github.com/x",
	} {
		r := &fakeResolver{addrs: addrs("140.82.112.3")}
		_, _, _, err := ResolveRepoHost(context.Background(), r, u)
		if !errors.Is(err, ErrHostForbidden) {
			t.Errorf("%s: err = %v, want ErrHostForbidden", u, err)
		}
		if len(r.calls) != 0 {
			t.Errorf("%s: resolver called %v", u, r.calls)
		}
		if !LiteralHostForbidden(u) {
			t.Errorf("%s: LiteralHostForbidden = false", u)
		}
	}
}

func TestResolveRepoHostInvalidURL(t *testing.T) {
	for _, u := range []string{"http://github.com/x", "ssh://git@github.com/x", "git://github.com/x",
		"git@github.com:x/y.git", "https://github.com:0/x", "https://github.com:99999/x", "https:///x", "https://git%68ub.com/x",
		"https://a@b@github.com/x"} {
		r := &fakeResolver{addrs: addrs("140.82.112.3")}
		_, _, _, err := ResolveRepoHost(context.Background(), r, u)
		if !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrHostForbidden) {
			t.Errorf("%s: err = %v, want ErrInvalid", u, err)
		}
		if len(r.calls) != 0 {
			t.Errorf("%s: resolver called", u)
		}
	}
}

// Task 6a STAFF-2: only an authoritative NXDOMAIN sets NotFound; SERVFAIL,
// temporary errors and timeouts stay retryable lookups.
func TestResolveRepoHostNotFound(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"nxdomain":  {&net.DNSError{Err: "no such host", Name: "nope.example", Server: "10.1.2.3:53", IsNotFound: true}, true},
		"wrapped":   {fmt.Errorf("lookup: %w", &net.DNSError{Err: "no such host", IsNotFound: true}), true},
		"temporary": {&net.DNSError{Err: "no such host", IsNotFound: true, IsTemporary: true}, false},
		"timeout":   {&net.DNSError{Err: "i/o timeout", IsTimeout: true}, false},
		"servfail":  {&net.DNSError{Err: "server misbehaving", IsTemporary: true}, false},
		"other":     {errors.New("boom"), false},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, err := ResolveRepoHost(context.Background(), &fakeResolver{err: tc.err}, "https://nope.example/x")
			var re *ResolveError
			if !errors.As(err, &re) || re.NotFound != tc.want {
				t.Fatalf("err = %v, NotFound want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), "10.1.2.3") || errors.Unwrap(err) != nil {
				t.Fatalf("message %q names the DNS server or has a cause", err)
			}
		})
	}
}

func TestResolveRepoHostLookupFailureIsRetryable(t *testing.T) {
	cause := errors.New("lookup evil.example on 10.1.2.3:53: server misbehaving")
	r := &fakeResolver{err: cause}
	_, _, _, err := ResolveRepoHost(context.Background(), r, "https://evil.example/x")
	var re *ResolveError
	if !errors.As(err, &re) || re.Err != cause {
		t.Fatalf("err = %v, want a ResolveError holding the cause", err)
	}
	if errors.Is(err, cause) || errors.Unwrap(err) != nil {
		t.Fatal("the cause must not be in the error chain (Temporal serialises it)")
	}
	if errors.Is(err, ErrHostForbidden) || errors.Is(err, ErrInvalid) {
		t.Fatal("a lookup failure must not be forbidden or invalid (it is retryable)")
	}
	if strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatalf("message %q names the DNS server", err)
	}
}

func TestResolveRepoHostCallerCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := &fakeResolver{sleep: time.Second}
	_, _, _, err := ResolveRepoHost(ctx, r, "https://github.com/x")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	var re *ResolveError
	if errors.As(err, &re) {
		t.Fatal("caller cancel must not be a ResolveError")
	}
}

func TestResolveRepoHostBounded(t *testing.T) {
	if ResolveTimeout != 5*time.Second {
		t.Fatalf("ResolveTimeout = %s, want 5s", ResolveTimeout)
	}
	var deadline time.Time
	r := resolverFunc(func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		deadline, _ = ctx.Deadline()
		return addrs("140.82.112.3"), nil
	})
	start := time.Now()
	if _, _, _, err := ResolveRepoHost(context.Background(), r, "https://github.com/x"); err != nil {
		t.Fatal(err)
	}
	if d := deadline.Sub(start); d <= 0 || d > ResolveTimeout+time.Second {
		t.Fatalf("lookup deadline %s after start, want about %s", d, ResolveTimeout)
	}
}

type resolverFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)

func (f resolverFunc) LookupNetIP(ctx context.Context, n, h string) ([]netip.Addr, error) {
	return f(ctx, n, h)
}

func TestLiteralHostForbiddenAllowsNames(t *testing.T) {
	for _, u := range []string{"https://github.com/x/y.git", "https://tok:pw@gitlab.com/x", "https://GitHub.com/x",
		"https://xn--bcher-kva.example/x", "https://git.example.com:8443/x", "https://my_host.example/x",
		"https://localhost.example.com/x", "https://1.2.3.4.example/x", "https://123.io/x"} {
		if LiteralHostForbidden(u) {
			t.Errorf("%s refused", u)
		}
	}
	// Unparseable or non-https: ValidRepoURL reports those.
	if LiteralHostForbidden("http://github.com/x") || LiteralHostForbidden("::") {
		t.Error("invalid URLs are ValidRepoURL's job")
	}
}
