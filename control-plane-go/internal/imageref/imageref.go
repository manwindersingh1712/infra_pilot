// Package imageref validates the image reference of an image service (Plan 4
// P2-7) and guards the registry host the Docker daemon would contact
// (Task 6a review SEC-5): `docker pull <tenant image>` makes the daemon
// resolve and fetch from a host the tenant chooses, so the host must be a
// public DNS name (never an IP literal, localhost, a single-label name such
// as a compose service, or the internal REGISTRY_HOST that holds every
// tenant's built images), and it must resolve to public addresses only.
//
// The daemon resolves the host again when it pulls (a rebinding DNS answer
// is not pinned: there is no pin for docker pull), and it follows the
// registry's token realm and manifest/blob redirects to hosts the registry
// names. A redirect to the internal registry is answered 401: it requires a
// login and image services pull with no credentials (Plan 4 P2-7 fix round,
// SEC-1, runtime.Clients). The FS-6 host egress firewall covers the
// private-network and metadata residuals (backlog FS-6, criterion (a)).
package imageref

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"infrapilot/internal/gitsrc"
)

// ErrInvalid: the reference is not a valid image reference. Messages never
// repeat the value.
var ErrInvalid = errors.New("invalid image reference")

// ErrHostForbidden: the registry host is not allowed (IP literal, localhost,
// single label, the internal registry, or it resolves to an address that is
// not public).
var ErrHostForbidden = errors.New("image registry host is not allowed")

// MaxLen bounds a whole reference; the name part is capped at 255 like
// Docker's.
const MaxLen = 512

const maxNameLen = 255

// hubAddr is what the daemon contacts for a Docker Hub image.
const hubAddr = "registry-1.docker.io:443"

var (
	domainRe    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*(?::[0-9]{1,5})?$`)
	componentRe = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	tagRe       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestRe    = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

// Ref is a parsed image reference. Domain is the registry as written
// (host[:port]); "" means Docker Hub.
type Ref struct {
	Domain string
	Path   string
	Tag    string
	Digest string
}

func invalid(why string) error { return fmt.Errorf("%w: %s", ErrInvalid, why) }

// Parse checks the Docker reference grammar: [domain/]path[:tag][@digest].
// The first component is a domain when it has a '.' or a ':' or is
// "localhost" (Docker's rule); path components are lowercase; the digest is
// sha256. Printable ASCII only, never a leading '-'.
func Parse(s string) (Ref, error) {
	if s == "" || len(s) > MaxLen {
		return Ref{}, invalid("must be 1 to 512 characters")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return Ref{}, invalid("must be printable ASCII without spaces")
		}
	}
	if strings.HasPrefix(s, "-") {
		return Ref{}, invalid("must not start with '-'")
	}
	var r Ref
	name := s
	if i := strings.IndexByte(s, '@'); i >= 0 {
		name, r.Digest = s[:i], s[i+1:]
		if !digestRe.MatchString(r.Digest) {
			return Ref{}, invalid("has an invalid digest (sha256:<64 hex>)")
		}
	}
	if i := strings.LastIndexByte(name, ':'); i > strings.LastIndexByte(name, '/') {
		name, r.Tag = name[:i], name[i+1:]
		if !tagRe.MatchString(r.Tag) {
			return Ref{}, invalid("has an invalid tag")
		}
	}
	if name == "" || len(name) > maxNameLen {
		return Ref{}, invalid("has an invalid name")
	}
	parts := strings.Split(name, "/")
	if len(parts) > 1 && (strings.ContainsAny(parts[0], ".:") || parts[0] == "localhost") {
		if !domainRe.MatchString(parts[0]) || !validPort(parts[0]) {
			return Ref{}, invalid("has an invalid registry host")
		}
		r.Domain, parts = parts[0], parts[1:]
		// SEC-5 (P2-7 fix round): a Docker Hub name with a port
		// (docker.io:5000) would be checked as Hub (registry-1.docker.io:443)
		// while the daemon contacts the host on that port: refused.
		if strings.Contains(r.Domain, ":") && r.isHub() {
			return Ref{}, invalid("names Docker Hub with a port")
		}
	}
	for _, p := range parts {
		if !componentRe.MatchString(p) {
			return Ref{}, invalid("has an invalid repository name (lowercase letters, digits, '.', '_' and '-')")
		}
	}
	r.Path = strings.Join(parts, "/")
	return r, nil
}

func validPort(domain string) bool {
	_, port, ok := strings.Cut(domain, ":")
	if !ok {
		return true
	}
	n := 0
	for _, c := range port {
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}

// host is the domain without its port, lowercased.
func (r Ref) host() string {
	h, _, _ := strings.Cut(r.Domain, ":")
	return strings.ToLower(h)
}

func (r Ref) isHub() bool {
	switch r.host() {
	case "", "docker.io", "index.docker.io", "registry-1.docker.io":
		return true
	}
	return false
}

// Check parses s and applies the registry-host rule without DNS (the API's
// check at create and settings time; the worker runs it again, then
// Resolve). internalRegistry is REGISTRY_HOST: its host is refused on any
// port.
func Check(s, internalRegistry string) (Ref, error) {
	r, err := Parse(s)
	if err != nil {
		return Ref{}, err
	}
	if r.Domain == "" {
		return r, nil
	}
	host := r.host()
	if gitsrc.LiteralHostForbidden("https://" + r.Domain + "/") {
		return Ref{}, ErrHostForbidden
	}
	// A single-label host (a compose service such as "registry" or
	// "postgres") only resolves on the worker's own networks.
	if !strings.Contains(host, ".") {
		return Ref{}, ErrHostForbidden
	}
	internal, _, _ := strings.Cut(strings.ToLower(internalRegistry), ":")
	if internal != "" && host == internal {
		return Ref{}, ErrHostForbidden
	}
	return r, nil
}

// RegistryAddr is host:port of the registry the daemon contacts first.
func (r Ref) RegistryAddr() string {
	if r.isHub() {
		return hubAddr
	}
	if strings.Contains(r.Domain, ":") {
		return r.Domain
	}
	return r.Domain + ":443"
}

// Resolve resolves the registry host (bounded by gitsrc.ResolveTimeout) and
// refuses it when any address is not public (gitsrc.ForbiddenAddr). Errors:
// ErrHostForbidden, *gitsrc.ResolveError (a DNS failure; NotFound for an
// authoritative NXDOMAIN), or ctx's error.
func Resolve(ctx context.Context, res gitsrc.Resolver, r Ref) error {
	_, _, _, err := gitsrc.ResolveRepoHost(ctx, res, "https://"+r.RegistryAddr()+"/")
	if errors.Is(err, gitsrc.ErrHostForbidden) || errors.Is(err, gitsrc.ErrInvalid) {
		return ErrHostForbidden
	}
	return err
}

// Name is the repository name the way Docker lists it in RepoDigests: a
// Docker Hub image without "docker.io/" and "library/", any other with its
// registry.
func (r Ref) Name() string {
	if r.isHub() {
		return strings.TrimPrefix(r.Path, "library/")
	}
	return r.Domain + "/" + r.Path
}

// Pin picks the RepoDigests entry of this repository and returns it
// ("<name>@sha256:<hex>"), or "" when there is none.
func (r Ref) Pin(repoDigests []string) string {
	for _, d := range repoDigests {
		name, digest, ok := strings.Cut(d, "@")
		if ok && name == r.Name() && digestRe.MatchString(digest) {
			return d
		}
	}
	return ""
}
