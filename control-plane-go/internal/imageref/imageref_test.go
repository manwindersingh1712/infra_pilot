package imageref

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"

	"infrapilot/internal/gitsrc"
)

const dg = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // gitleaks:allow

func TestParseAccepts(t *testing.T) {
	for in, want := range map[string]Ref{
		"nginx":                              {Path: "nginx"},
		"nginx:alpine":                       {Path: "nginx", Tag: "alpine"},
		"traefik/whoami":                     {Path: "traefik/whoami"},
		"traefik/whoami:v1.10":               {Path: "traefik/whoami", Tag: "v1.10"},
		"docker.io/library/nginx:1.27":       {Domain: "docker.io", Path: "library/nginx", Tag: "1.27"},
		"ghcr.io/owner/app:latest":           {Domain: "ghcr.io", Path: "owner/app", Tag: "latest"},
		"registry.example.com:5000/team/app": {Domain: "registry.example.com:5000", Path: "team/app"},
		"nginx@" + dg:                        {Path: "nginx", Digest: dg},
		"nginx:alpine@" + dg:                 {Path: "nginx", Tag: "alpine", Digest: dg},
		"quay.io/a/b__c.d-e:T_1.x-2":         {Domain: "quay.io", Path: "a/b__c.d-e", Tag: "T_1.x-2"},
	} {
		got, err := Parse(in)
		if err != nil {
			t.Errorf("Parse(%q): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("Parse(%q) = %+v, want %+v", in, got, want)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for _, in := range []string{
		"", "-nginx", "--help", "Nginx", "nginx:", "nginx@", "nginx@sha256:abc", "nginx@md5:" + strings.Repeat("a", 32),
		"nginx:alpine:x", "/nginx", "nginx/", "a//b", "nginx latest", "nginx\n", "ngínx", "ghcr.io/", "ghcr.io/Owner/app",
		"[::1]:5000/x", "nginx:-tag", "nginx:" + strings.Repeat("a", 129), "a/" + strings.Repeat("b", 260),
		"nginx@" + dg + "@" + dg, "-x.io/a", "x..io/a", "x.io:99999/a", "x.io:/a", "a._b",
	} {
		if _, err := Parse(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%q) = %v, want ErrInvalid", in, err)
		}
	}
}

func TestParseErrorNeverEchoesTheValue(t *testing.T) {
	_, err := Parse("Secret-Looking-Thing")
	if err == nil || strings.Contains(err.Error(), "Secret") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckRegistryHost(t *testing.T) {
	ok := []string{"nginx:alpine", "traefik/whoami", "docker.io/library/nginx", "ghcr.io/o/a", "registry.example.com:5000/a"}
	for _, in := range ok {
		if _, err := Check(in, "localhost:5001"); err != nil {
			t.Errorf("Check(%q) = %v", in, err)
		}
	}
	forbidden := []string{
		"localhost:5001/other-tenant", "localhost/x", "LOCALHOST:5001/x", "foo.localhost/x",
		"127.0.0.1:5001/x", "10.0.0.5:5000/x", "169.254.169.254/x", "127.1:5000/x", "0x7f.1/x",
		"registry:5000/x", "postgres:5432/x", "localhost.localdomain/x",
		"registry.internal.example:5000/x", // the configured internal registry, any port
	}
	for _, in := range forbidden {
		if _, err := Check(in, "registry.internal.example:5000"); !errors.Is(err, ErrHostForbidden) {
			t.Errorf("Check(%q) = %v, want ErrHostForbidden", in, err)
		}
	}
	if _, err := Check("Registry.Internal.Example/x", "registry.internal.example:5000"); !errors.Is(err, ErrHostForbidden) {
		t.Errorf("internal registry on another port or case = %v", err)
	}
	if _, err := Check("Nginx", "localhost:5001"); !errors.Is(err, ErrInvalid) {
		t.Errorf("shape error = %v", err)
	}
}

func TestNameAndPinned(t *testing.T) {
	for in, want := range map[string]string{
		"nginx:alpine":                   "nginx",
		"docker.io/library/nginx:alpine": "nginx",
		"index.docker.io/library/nginx":  "nginx",
		"docker.io/traefik/whoami":       "traefik/whoami",
		"traefik/whoami:v1":              "traefik/whoami",
		"ghcr.io/o/a:1":                  "ghcr.io/o/a",
		"library/nginx":                  "nginx",
	} {
		r, err := Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Name(); got != want {
			t.Errorf("Name(%q) = %q, want %q", in, got, want)
		}
	}
	r, _ := Parse("nginx:alpine")
	if got := r.Pin([]string{"other@" + dg, "nginx@" + dg}); got != "nginx@"+dg {
		t.Errorf("Pin = %q", got)
	}
	if got := r.Pin([]string{"other@" + dg}); got != "" {
		t.Errorf("Pin without a matching digest = %q", got)
	}
	if got := r.Pin([]string{"nginx@sha256:short"}); got != "" {
		t.Errorf("Pin with a malformed digest = %q", got)
	}
}

func TestRegistryAddr(t *testing.T) {
	for in, want := range map[string]string{
		"nginx":                              "registry-1.docker.io:443",
		"docker.io/library/nginx":            "registry-1.docker.io:443",
		"index.docker.io/x/y":                "registry-1.docker.io:443",
		"ghcr.io/o/a":                        "ghcr.io:443",
		"registry.example.com:5000/team/app": "registry.example.com:5000",
	} {
		r, _ := Parse(in)
		if got := r.RegistryAddr(); got != want {
			t.Errorf("RegistryAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	a, ok := f[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return a, nil
}

func TestResolveRefusesPrivateAddresses(t *testing.T) {
	r := fakeResolver{
		"registry-1.docker.io": {netip.MustParseAddr("44.205.64.79")},
		"evil.example":         {netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("169.254.169.254")},
		"private.example":      {netip.MustParseAddr("10.0.0.5")},
	}
	ok, _ := Parse("nginx")
	if err := Resolve(context.Background(), r, ok); err != nil {
		t.Fatalf("hub: %v", err)
	}
	for _, in := range []string{"evil.example/x", "private.example:5000/x"} {
		ref, _ := Parse(in)
		if err := Resolve(context.Background(), r, ref); !errors.Is(err, ErrHostForbidden) {
			t.Errorf("Resolve(%q) = %v, want ErrHostForbidden", in, err)
		}
	}
	missing, _ := Parse("missing.example/x")
	var re *gitsrc.ResolveError
	if err := Resolve(context.Background(), r, missing); !errors.As(err, &re) {
		t.Errorf("lookup failure = %v, want *gitsrc.ResolveError", err)
	}
}

// SEC-5 (P2-7 fix round): a Docker Hub name written with a port is refused
// as invalid (it would be checked as Hub while the daemon contacts that
// port); Hub names without a port stay valid.
func TestHubDomainWithPortRefused(t *testing.T) {
	for _, in := range []string{"docker.io:5000/x", "index.docker.io:8443/library/nginx", "registry-1.docker.io:443/library/nginx:1",
		"DOCKER.IO:5000/x", "docker.io:443/x@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"} { // gitleaks:allow
		if _, err := Parse(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%q) = %v, want ErrInvalid", in, err)
		}
		if _, err := Check(in, "localhost:5001"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Check(%q) = %v, want ErrInvalid", in, err)
		}
	}
	for _, in := range []string{"docker.io/library/nginx", "index.docker.io/library/nginx:1", "registry-1.docker.io/x"} {
		if _, err := Check(in, "localhost:5001"); err != nil {
			t.Errorf("Check(%q) = %v", in, err)
		}
	}
}
