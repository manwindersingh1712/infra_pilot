package runtime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Docker client contexts (Plan 4 P2-7 fix round, SEC-1/SEC-2, CTO ruling 1).
// The internal registry (REGISTRY_HOST) requires a login; the daemon holds no
// registry credentials of its own, they come with each request from the
// docker CLI, read from the CLI's config directory (DOCKER_CONFIG). So the
// config a command runs with decides which credentials it can offer:
//
//   - tenant: a config with no usable credentials. Every pull (and run or
//     create) of a tenant-chosen image uses it, so a registry redirect to the
//     internal registry arrives anonymous and gets 401, and the operator's own
//     logins are never offered to a tenant's registry.
//   - registry: a config holding only auths[REGISTRY_HOST], written by the
//     worker at startup. docker push and every pull or run of a
//     REGISTRY_HOST/... reference use it.
//   - operator: the worker's own environment (HOME, DOCKER_CONFIG,
//     BUILDX_CONFIG passed through): docker buildx (the builders live there),
//     managed-database and PROBE_IMAGE pulls, and everything that does not
//     talk to a registry.
type ClientContext string

const (
	ClientOperator ClientContext = "operator"
	ClientRegistry ClientContext = "registry"
	ClientTenant   ClientContext = "tenant"
)

// tenantConfigJSON is the tenant config. Not "{}": the docker CLI treats a
// config without any auth entry as "no store chosen" and falls back to the
// platform's credential helper (docker-credential-osxkeychain on macOS,
// -secretservice or -pass on Linux) when it is on PATH, which would offer
// the operator's keychain logins (cli/config.LoadDefaultConfigFile,
// ContainsAuth). One empty entry for a host under .invalid (never resolvable,
// and refused by the image guard) makes it a file store with no credentials.
const tenantConfigJSON = `{"auths":{"cp-no-credentials.invalid":{}}}` + "\n"

// configFileName is the docker CLI's config file inside DOCKER_CONFIG.
const configFileName = "config.json"

// Clients holds the worker-owned config directories and picks one per
// command. Build it with NewClients; a nil *Clients runs everything in the
// operator context, except tenant pulls, which it refuses.
type Clients struct {
	base         string // the worker-owned parent directory (Close removes it)
	registryHost string
	tenantDir    string
	registryDir  string // "" when no registry credentials are configured
	dockerHost   string // the operator's daemon endpoint; "" when DOCKER_HOST is inherited
}

// ClientsOptions configure NewClients.
type ClientsOptions struct {
	RegistryHost string // REGISTRY_HOST, exactly as configured
	User         string // REGISTRY_USER; "" means no credentials (development only)
	Password     string // REGISTRY_PASSWORD (secret)
	// Root is the parent of the worker-owned directory; "" means os.TempDir().
	Root string
	// Getenv reads the worker's environment (os.Getenv).
	Getenv func(string) string
}

// ErrDockerEndpoint is NewClients' error when the operator's docker endpoint
// cannot be carried into the tenant and registry contexts.
var ErrDockerEndpoint = errors.New("docker endpoint")

// NewClients writes the tenant and registry configs into a fresh 0700
// directory (each config.json 0600, each context directory 0700) and pins
// the operator's daemon endpoint for them: those contexts have their own
// DOCKER_CONFIG, so the CLI would not find the operator's current context
// (Docker Desktop's desktop-linux, for example) there. With DOCKER_HOST set
// in the worker's environment it is inherited as is (with DOCKER_CERT_PATH
// and DOCKER_TLS_VERIFY); otherwise the current context's host is read with
// `docker context inspect` and must be a unix or ssh endpoint (a tcp
// endpoint's TLS material lives in the context store: set DOCKER_HOST and the
// TLS variables instead).
func NewClients(ctx context.Context, r Runner, o ClientsOptions) (*Clients, error) {
	if o.RegistryHost == "" {
		return nil, errors.New("clients: no registry host")
	}
	if (o.User == "") != (o.Password == "") {
		return nil, errors.New("clients: registry user and password must be set together")
	}
	getenv := o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	c := &Clients{registryHost: o.RegistryHost}
	if strings.TrimSpace(getenv("DOCKER_HOST")) == "" {
		out, err := r.Run(ctx, "", "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if err != nil {
			return nil, fmt.Errorf("%w: reading the current docker context: %w", ErrDockerEndpoint, err)
		}
		host := strings.TrimSpace(out)
		if !strings.HasPrefix(host, "unix://") && !strings.HasPrefix(host, "ssh://") && !strings.HasPrefix(host, "npipe://") {
			return nil, fmt.Errorf("%w: the current docker context's endpoint %.80q is not a unix or ssh socket; set DOCKER_HOST (and DOCKER_TLS_VERIFY/DOCKER_CERT_PATH) for the worker", ErrDockerEndpoint, host)
		}
		c.dockerHost = host
	}
	root := o.Root
	if root == "" {
		root = os.TempDir()
	}
	base, err := os.MkdirTemp(root, "cp-docker-") // 0700
	if err != nil {
		return nil, err
	}
	c.base = base
	c.tenantDir = filepath.Join(base, "tenant")
	if err := writeClientConfig(c.tenantDir, []byte(tenantConfigJSON)); err != nil {
		return nil, err
	}
	if o.User != "" {
		data, err := registryConfigJSON(o.RegistryHost, o.User, o.Password)
		if err != nil {
			return nil, err
		}
		c.registryDir = filepath.Join(base, "registry")
		if err := writeClientConfig(c.registryDir, data); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// registryConfigJSON is the registry context's config.json: only
// auths[host] (the exact REGISTRY_HOST string), no credsStore, no helpers.
func registryConfigJSON(host, user, password string) ([]byte, error) {
	type auth struct {
		Auth string `json:"auth"`
	}
	cfg := struct {
		Auths map[string]auth `json:"auths"`
	}{Auths: map[string]auth{host: {Auth: base64.StdEncoding.EncodeToString([]byte(user + ":" + password))}}}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, errors.New("clients: encoding the registry config failed")
	}
	return append(b, '\n'), nil
}

// writeClientConfig creates dir (0700) and dir/config.json (0600).
func writeClientConfig(dir string, data []byte) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	// #nosec G306 -- 0600 is the intended mode (owner only).
	return os.WriteFile(filepath.Join(dir, configFileName), data, 0o600)
}

// Close removes the config directories (the registry config holds the
// login). The worker calls it on shutdown; a killed worker leaves its
// directory (0700, in its temp dir) behind.
func (c *Clients) Close() error {
	if c == nil || c.base == "" {
		return nil
	}
	return os.RemoveAll(c.base)
}

// Context picks the client context of a docker command that may contact a
// registry for image (the one rule, CTO ruling 1): a tenant-chosen image
// (tenant, an image service's image) always gets the tenant context, a
// reference whose registry is REGISTRY_HOST the registry context, anything
// else the operator context. Tenant comes first: the image guard refuses
// REGISTRY_HOST for image services anyway, and if one ever got through, its
// pull must still be anonymous.
func (c *Clients) Context(image string, tenant bool) ClientContext {
	if tenant {
		return ClientTenant
	}
	if c != nil && c.isRegistryRef(image) {
		return ClientRegistry
	}
	return ClientOperator
}

// isRegistryRef reports whether image names REGISTRY_HOST as its registry
// (the exact host:port string, case-insensitively).
func (c *Clients) isRegistryRef(image string) bool {
	if c.registryHost == "" {
		return false
	}
	domain, _, ok := strings.Cut(image, "/")
	return ok && strings.EqualFold(domain, c.registryHost)
}

// errNoTenantConfig: a tenant command without a tenant config would run with
// the operator's credentials (SEC-2); it is refused instead.
var errNoTenantConfig = errors.New("docker: the tenant client config is not set up")

// Env is the environment a command of context k adds to the base env (nil
// for the operator context). The tenant and registry contexts get their
// DOCKER_CONFIG and, when the worker does not set DOCKER_HOST itself, the
// operator's endpoint. Without registry credentials (development before the
// registry rollout) the registry context uses the tenant config: no
// credentials at all, which works only against an open registry.
func (c *Clients) Env(k ClientContext) (map[string]string, error) {
	if k == ClientOperator {
		return nil, nil
	}
	if c == nil || c.tenantDir == "" {
		if k == ClientTenant {
			return nil, errNoTenantConfig
		}
		return nil, nil // no Clients at all (tests): registry refs run as the operator
	}
	dir := c.tenantDir
	if k == ClientRegistry && c.registryDir != "" {
		dir = c.registryDir
	}
	env := map[string]string{"DOCKER_CONFIG": dir}
	if c.dockerHost != "" {
		env["DOCKER_HOST"] = c.dockerHost
	}
	return env, nil
}

// HasRegistryCredentials reports whether the registry context carries a login.
func (c *Clients) HasRegistryCredentials() bool { return c != nil && c.registryDir != "" }

// RegistryEnv is the registry context's env for callers outside this
// package that run docker push through a Runner (build.Builder.PushEnv).
func (c *Clients) RegistryEnv() map[string]string {
	env, _ := c.Env(ClientRegistry)
	return env
}

// TenantDir and RegistryDir are the config directories (tests, startup log).
func (c *Clients) TenantDir() string   { return c.tenantDir }
func (c *Clients) RegistryDir() string { return c.registryDir }

// registryUserRE: htpasswd user names cannot hold ':'; keep them to a plain set.
var registryUserRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Registry password bounds: bcrypt reads at most 72 bytes.
const (
	MinRegistryPasswordBytes = 16
	MaxRegistryPasswordBytes = 72
)

// CheckRegistryCredentials validates REGISTRY_USER and REGISTRY_PASSWORD
// (config and the htpasswd step share it). Errors never hold the password.
func CheckRegistryCredentials(user, password string) error {
	if !registryUserRE.MatchString(user) {
		return errors.New("REGISTRY_USER must be 1 to 64 letters, digits, '.', '_' or '-'")
	}
	if len(password) < MinRegistryPasswordBytes || len(password) > MaxRegistryPasswordBytes {
		return fmt.Errorf("REGISTRY_PASSWORD must be %d to %d bytes (openssl rand -hex 24)", MinRegistryPasswordBytes, MaxRegistryPasswordBytes)
	}
	for i := 0; i < len(password); i++ {
		if password[i] <= 0x20 || password[i] >= 0x7f {
			return errors.New("REGISTRY_PASSWORD must be printable ASCII without spaces")
		}
	}
	return nil
}

// HTPasswdLine is the registry's htpasswd entry for user: "user:<bcrypt>\n".
func HTPasswdLine(user, password string) ([]byte, error) {
	if err := CheckRegistryCredentials(user, password); err != nil {
		return nil, err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, errors.New("htpasswd: hashing failed")
	}
	return []byte(user + ":" + string(h) + "\n"), nil
}

// registryAuthCheckRepo is a repository nobody pushes: asking for its
// manifest answers 401 from a registry that requires a login and "manifest
// unknown" from one that serves anonymous (or authenticated) requests.
const registryAuthCheckRepo = "cp-auth-check"

// ErrRegistryOpen: the internal registry answered an anonymous request.
var ErrRegistryOpen = errors.New("the internal registry serves anonymous requests")

// ErrRegistryLogin: the registry refused the worker's own credentials.
var ErrRegistryLogin = errors.New("the internal registry refused the worker's credentials")

// registryAuthCheckRef is the reference both checks pull.
func (c *Clients) registryAuthCheckRef() string {
	return c.registryHost + "/" + registryAuthCheckRepo + ":none"
}

// classifyRegistryCheck reads a check pull's outcome: answered 401 (login
// required or refused), answered "not found" (the request was served), or
// anything else (registry down: unknown).
func classifyRegistryCheck(err error) (unauthorized, notFound bool) {
	if err == nil {
		return false, false
	}
	m := strings.ToLower(err.Error())
	switch {
	case strings.Contains(m, "no basic auth credentials"), strings.Contains(m, "unauthorized"),
		strings.Contains(m, "authentication required"):
		return true, false
	case strings.Contains(m, "manifest unknown"), strings.Contains(m, "not found"):
		return false, true
	}
	return false, false
}

// CheckRegistryProtected asks dockerd, through the tenant context, for a
// manifest that does not exist on REGISTRY_HOST: the exact network path of a
// redirected tenant pull (ruling 1). nil: the registry requires a login.
// ErrRegistryOpen: it served the anonymous request. Any other error
// (registry down, daemon error) is unknown and worth a retry.
func (d Docker) CheckRegistryProtected(ctx context.Context) error {
	if d.Clients == nil {
		return errNoTenantConfig
	}
	_, err := d.run(ctx, ClientTenant, "pull", d.Clients.registryAuthCheckRef())
	unauthorized, notFound := classifyRegistryCheck(err)
	switch {
	case unauthorized:
		return nil
	case notFound:
		return ErrRegistryOpen
	case err == nil:
		return ErrRegistryOpen // something answered with an image: certainly not protected
	}
	return fmt.Errorf("internal registry check failed: %w", err)
}

// CheckRegistryLogin checks that the registry context works: an
// authenticated request for the missing manifest answers "manifest unknown",
// not 401 (worker startup; fatal outside development).
func (d Docker) CheckRegistryLogin(ctx context.Context) error {
	if !d.Clients.HasRegistryCredentials() {
		return errors.New("no registry credentials configured (REGISTRY_USER, REGISTRY_PASSWORD)")
	}
	_, err := d.run(ctx, ClientRegistry, "pull", d.Clients.registryAuthCheckRef())
	unauthorized, notFound := classifyRegistryCheck(err)
	switch {
	case notFound:
		return nil
	case unauthorized:
		return ErrRegistryLogin
	case err == nil:
		return nil
	}
	return fmt.Errorf("internal registry login check failed: %w", err)
}
