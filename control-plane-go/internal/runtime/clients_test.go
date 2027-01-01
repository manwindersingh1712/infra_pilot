package runtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"infrapilot/internal/config"
	"infrapilot/internal/testutil"
)

// sentinelPassword must never appear in an argv, an env value, an error or a
// log line; only in the registry config file.
const sentinelPassword = "cp-sentinel-9f3c2a7b1e5d4c6a" // gitleaks:allow

func testClients(t *testing.T, r *testutil.FakeRunner, user, password string) *Clients {
	t.Helper()
	c, err := NewClients(context.Background(), r, ClientsOptions{
		RegistryHost: "localhost:5001", User: user, Password: password, Root: t.TempDir(),
		Getenv: func(string) string { return "" },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func contextRunner() *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.String() == "docker context inspect --format {{.Endpoints.docker.Host}}" {
			return "unix:///Users/op/.docker/run/docker.sock\n", nil
		}
		return "", nil
	}}
}

// The one rule (CTO ruling 1), as a table.
func TestClientsContextTable(t *testing.T) {
	c := testClients(t, contextRunner(), "cp", sentinelPassword)
	for _, tc := range []struct {
		image  string
		tenant bool
		want   ClientContext
	}{
		{"localhost:5001/svc1:main", false, ClientRegistry},
		{"LOCALHOST:5001/svc1@sha256:abc", false, ClientRegistry},
		{"localhost:5002/svc1:main", false, ClientOperator},
		{"localhost:5001", false, ClientOperator}, // a Hub image named localhost:5001
		{"redis:7-alpine", false, ClientOperator},
		{"busybox:1.36", false, ClientOperator},
		{"postgres:16", false, ClientOperator},
		{"nginx:alpine", true, ClientTenant},
		{"ghcr.io/o/a@sha256:abc", true, ClientTenant},
		{"localhost:5001/svc1:main", true, ClientTenant}, // tenant wins: never the registry login
	} {
		if got := c.Context(tc.image, tc.tenant); got != tc.want {
			t.Errorf("Context(%q, %v) = %s, want %s", tc.image, tc.tenant, got, tc.want)
		}
	}
	var none *Clients
	if none.Context("localhost:5001/x:1", false) != ClientOperator || none.Context("nginx", true) != ClientTenant {
		t.Fatal("nil Clients")
	}
	if _, err := none.Env(ClientTenant); err == nil {
		t.Fatal("a nil Clients must refuse the tenant context")
	}
}

// The configs on disk: the tenant config has no usable credential (and is
// not "{}", which makes the CLI use the platform keychain helper); the
// registry config holds only auths[REGISTRY_HOST]; files 0600, dirs 0700.
func TestNewClientsWritesConfigs(t *testing.T) {
	r := contextRunner()
	c := testClients(t, r, "cp", sentinelPassword)

	for _, dir := range []string{filepath.Dir(c.TenantDir()), c.TenantDir(), c.RegistryDir()} {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 || !fi.IsDir() {
			t.Fatalf("%s: %v %v", dir, fi.Mode(), err)
		}
	}
	tenant, err := os.ReadFile(filepath.Join(c.TenantDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tcfg map[string]json.RawMessage
	if err := json.Unmarshal(tenant, &tcfg); err != nil {
		t.Fatal(err)
	}
	var tauths map[string]map[string]any
	if err := json.Unmarshal(tcfg["auths"], &tauths); err != nil {
		t.Fatal(err)
	}
	if len(tcfg) != 1 || len(tauths) != 1 || len(tauths["cp-no-credentials.invalid"]) != 0 {
		t.Fatalf("tenant config %s", tenant)
	}

	reg, err := os.ReadFile(filepath.Join(c.RegistryDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rcfg struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(reg, &raw); err != nil || len(raw) != 1 {
		t.Fatalf("registry config has other keys: %s", reg)
	}
	if err := json.Unmarshal(reg, &rcfg); err != nil {
		t.Fatal(err)
	}
	dec, _ := base64.StdEncoding.DecodeString(rcfg.Auths["localhost:5001"].Auth)
	if len(rcfg.Auths) != 1 || string(dec) != "cp:"+sentinelPassword {
		t.Fatalf("registry auths %v", rcfg.Auths)
	}
	for _, f := range []string{filepath.Join(c.TenantDir(), "config.json"), filepath.Join(c.RegistryDir(), "config.json")} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi.Mode(), err)
		}
	}

	env, _ := c.Env(ClientRegistry)
	if env["DOCKER_CONFIG"] != c.RegistryDir() || env["DOCKER_HOST"] != "unix:///Users/op/.docker/run/docker.sock" {
		t.Fatalf("registry env %v", env)
	}
	env, _ = c.Env(ClientTenant)
	if env["DOCKER_CONFIG"] != c.TenantDir() || len(env) != 2 {
		t.Fatalf("tenant env %v", env)
	}
	if env, _ := c.Env(ClientOperator); env != nil {
		t.Fatalf("operator env %v", env)
	}
}

func TestNewClientsEndpoint(t *testing.T) {
	// DOCKER_HOST set: inherited, no context lookup, no DOCKER_HOST added.
	r := &testutil.FakeRunner{}
	c, err := NewClients(context.Background(), r, ClientsOptions{RegistryHost: "localhost:5001", Root: t.TempDir(),
		Getenv: func(k string) string {
			if k == "DOCKER_HOST" {
				return "unix:///var/run/docker.sock"
			}
			return ""
		}})
	if err != nil || len(r.Commands()) != 0 {
		t.Fatalf("%v %v", err, r.Commands())
	}
	if env, _ := c.Env(ClientTenant); env["DOCKER_HOST"] != "" {
		t.Fatalf("env %v", env)
	}
	// No credentials (development): the registry context is the tenant config.
	if env, _ := c.Env(ClientRegistry); env["DOCKER_CONFIG"] != c.TenantDir() || c.HasRegistryCredentials() {
		t.Fatalf("env %v", env)
	}
	// A tcp context endpoint cannot carry its TLS material: refused.
	r = &testutil.FakeRunner{Handle: func(testutil.Call) (string, error) { return "tcp://10.0.0.5:2376", nil }}
	if _, err := NewClients(context.Background(), r, ClientsOptions{RegistryHost: "localhost:5001", Root: t.TempDir(),
		Getenv: func(string) string { return "" }}); !errors.Is(err, ErrDockerEndpoint) {
		t.Fatalf("tcp endpoint: %v", err)
	}
	// User without password (or the reverse) is refused.
	if _, err := NewClients(context.Background(), contextRunner(), ClientsOptions{RegistryHost: "localhost:5001", User: "cp",
		Root: t.TempDir(), Getenv: func(string) string { return "" }}); err == nil {
		t.Fatal("user without password accepted")
	}
}

// Every docker invocation that may reach a registry runs with the config of
// its context: DOCKER_CONFIG = tenant dir for the image-service pulls,
// registry dir for REGISTRY_HOST pulls and runs, the operator env (Run, no
// extra env) for managed and probe images.
func TestDockerInvocationEnv(t *testing.T) {
	r := contextRunner()
	c := testClients(t, r, "cp", sentinelPassword)
	d := Docker{R: r, Limits: Limits{Memory: "256m", CPUs: "0.5", Pids: 64}, ProbeImage: "busybox:1.36", Clients: c}
	ctx := context.Background()
	mustNil := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	mustNil(d.PullTenant(ctx, "nginx:alpine"))
	mustNil(d.Pull(ctx, "localhost:5001/svc1:main"))
	mustNil(d.Pull(ctx, "busybox:1.36"))
	mustNil(d.Pull(ctx, "redis:7-alpine"))
	_, err := d.Run(ctx, RunSpec{Image: "nginx@sha256:abc", Name: "cp-d1", Network: "n", Tenant: true})
	mustNil(err)
	_, err = d.Run(ctx, RunSpec{Image: "localhost:5001/svc1:main", Name: "cp-d2", Network: "n"})
	mustNil(err)
	_, err = d.Run(ctx, RunSpec{Image: "redis:7-alpine", Name: "cp-d3", Network: "n"})
	mustNil(err)
	_, err = d.RunOnce(ctx, RunSpec{Image: "nginx@sha256:abc", Name: "cp-pre-d1", Network: "n", Tenant: true},
		[]string{"sh", "-c", "true"}, time.Minute, &bytes.Buffer{})
	if err != nil && !strings.Contains(err.Error(), "docker wait") {
		t.Fatal(err)
	}

	want := map[string]string{ // command prefix -> DOCKER_CONFIG ("" = operator: no env)
		"docker pull nginx:alpine":             c.TenantDir(),
		"docker pull localhost:5001/svc1:main": c.RegistryDir(),
		"docker pull busybox:1.36":             "",
		"docker pull redis:7-alpine":           "",
		"docker run -d --name cp-d1 ":          c.TenantDir(),
		"docker run -d --name cp-d2 ":          c.RegistryDir(),
		"docker run -d --name cp-d3 ":          "",
		"docker create --name cp-pre-d1 ":      c.TenantDir(),
	}
	seen := map[string]bool{}
	for _, call := range r.Calls() {
		s := call.String()
		for prefix, dir := range want {
			if !strings.HasPrefix(s, prefix) {
				continue
			}
			seen[prefix] = true
			if call.Env["DOCKER_CONFIG"] != dir {
				t.Errorf("%s: DOCKER_CONFIG %q, want %q", prefix, call.Env["DOCKER_CONFIG"], dir)
			}
			if dir == "" && call.Env != nil {
				t.Errorf("%s: operator command got env %v", prefix, call.Env)
			}
		}
	}
	for prefix := range want {
		if !seen[prefix] {
			t.Errorf("no call %q in %v", prefix, r.Commands())
		}
	}
	// Without Clients a tenant pull is refused, never run as the operator.
	if err := (Docker{R: r}).PullTenant(ctx, "nginx"); err == nil {
		t.Fatal("tenant pull without Clients")
	}
}

// The open-registry check and the login check read dockerd's answer.
func TestRegistryChecks(t *testing.T) {
	answer := func(msg string) *testutil.FakeRunner {
		return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
			if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "pull" {
				if msg == "" {
					return "", nil
				}
				return "", NewExitError(1, msg, "docker pull: exit status 1: "+msg)
			}
			return "unix:///var/run/docker.sock", nil
		}}
	}
	for msg, want := range map[string]error{
		`Error response from daemon: failed to resolve reference "localhost:5001/cp-auth-check:none": pull access denied, repository does not exist or may require authorization: authorization failed: no basic auth credentials`: nil,
		`Error response from daemon: failed to resolve reference "localhost:5001/cp-auth-check:none": localhost:5001/cp-auth-check:none: not found`:                                                                                ErrRegistryOpen,
		"Error response from daemon: manifest for localhost:5001/cp-auth-check:none not found: manifest unknown":                                                                                                                   ErrRegistryOpen,
	} {
		r := answer(msg)
		d := Docker{R: r, Clients: testClients(t, r, "cp", sentinelPassword)}
		if err := d.CheckRegistryProtected(context.Background()); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("%q: %v, want %v", msg, err, want)
		}
		for _, call := range r.Calls() {
			if call.Args[0] == "pull" && call.Env["DOCKER_CONFIG"] != d.Clients.TenantDir() {
				t.Errorf("the check did not use the tenant context: %v", call.Env)
			}
		}
	}
	r := answer("Error response from daemon: dial tcp 127.0.0.1:5001: connect: connection refused")
	d := Docker{R: r, Clients: testClients(t, r, "cp", sentinelPassword)}
	if err := d.CheckRegistryProtected(context.Background()); err == nil || errors.Is(err, ErrRegistryOpen) {
		t.Fatalf("registry down: %v", err)
	}

	r = answer(`Error response from daemon: failed to resolve reference "localhost:5001/cp-auth-check:none": localhost:5001/cp-auth-check:none: not found`)
	d = Docker{R: r, Clients: testClients(t, r, "cp", sentinelPassword)}
	if err := d.CheckRegistryLogin(context.Background()); err != nil {
		t.Fatalf("login ok: %v", err)
	}
	r = answer("Error response from daemon: unauthorized: authentication required")
	d = Docker{R: r, Clients: testClients(t, r, "cp", sentinelPassword)}
	if err := d.CheckRegistryLogin(context.Background()); !errors.Is(err, ErrRegistryLogin) {
		t.Fatalf("login refused: %v", err)
	}
	for _, call := range r.Calls() {
		if call.Args[0] == "pull" && call.Env["DOCKER_CONFIG"] != d.Clients.RegistryDir() {
			t.Errorf("the login check did not use the registry context: %v", call.Env)
		}
	}
}

// The password reaches only the registry config file: never an argv, an env
// value, an error or a log line (sentinel).
func TestRegistryPasswordNeverLeaks(t *testing.T) {
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Args[0] == "context" {
			return "unix:///var/run/docker.sock", nil
		}
		return "", NewExitError(1, "unauthorized: authentication required", "docker "+c.Args[0]+": exit status 1: unauthorized: authentication required")
	}}
	c := testClients(t, r, "cp", sentinelPassword)
	d := Docker{R: r, Clients: c}
	ctx := context.Background()
	var errs []error
	errs = append(errs, d.Pull(ctx, "localhost:5001/s:main"), d.PullTenant(ctx, "nginx"), d.CheckRegistryLogin(ctx), d.CheckRegistryProtected(ctx))
	_, err := d.Run(ctx, RunSpec{Image: "localhost:5001/s:main", Name: "cp-x", Network: "n"})
	errs = append(errs, err)
	errs = append(errs, CheckRegistryCredentials("cp", sentinelPassword+" x"), CheckRegistryCredentials("c:p", sentinelPassword))
	for _, e := range errs {
		if e != nil {
			log.Warn("docker failed", "err", e)
		}
	}
	for _, call := range r.Calls() {
		if strings.Contains(strings.Join(call.Args, " "), sentinelPassword) {
			t.Fatalf("password in argv: %v", call.Args)
		}
		for k, v := range call.Env {
			if strings.Contains(v, sentinelPassword) || strings.Contains(v, base64.StdEncoding.EncodeToString([]byte("cp:"+sentinelPassword))) {
				t.Fatalf("password in env %s", k)
			}
		}
	}
	if strings.Contains(logBuf.String(), sentinelPassword) {
		t.Fatalf("password in a log line: %s", logBuf.String())
	}
	reg, _ := os.ReadFile(filepath.Join(c.RegistryDir(), "config.json"))
	if !strings.Contains(string(reg), base64.StdEncoding.EncodeToString([]byte("cp:"+sentinelPassword))) {
		t.Fatal("the registry config must hold the credential")
	}
}

func TestHTPasswdLine(t *testing.T) {
	line, err := HTPasswdLine("cp", sentinelPassword)
	if err != nil {
		t.Fatal(err)
	}
	user, hash, ok := strings.Cut(strings.TrimSuffix(string(line), "\n"), ":")
	if !ok || user != "cp" || !strings.HasPrefix(hash, "$2") || bcrypt.CompareHashAndPassword([]byte(hash), []byte(sentinelPassword)) != nil {
		t.Fatalf("line %q", line)
	}
	if strings.Contains(string(line), sentinelPassword) {
		t.Fatal("plain password in the htpasswd line")
	}
	for _, c := range []struct{ user, pass string }{
		{"", sentinelPassword}, {"c:p", sentinelPassword}, {"cp", "short"}, {"cp", strings.Repeat("a", 73)},
		{"cp", "has space in it 123456"}, {"cp", "tab\tin-it-1234567890"},
	} {
		if _, err := HTPasswdLine(c.user, c.pass); err == nil {
			t.Errorf("accepted %q/%q", c.user, c.pass)
		} else if c.pass != "" && len(c.pass) > 5 && strings.Contains(err.Error(), c.pass) {
			t.Errorf("error holds the password: %v", err)
		}
	}
}

// config.Load and CheckRegistryCredentials apply the same rule (config does
// not import runtime).
func TestRegistryCredentialRuleMatchesConfig(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, c := range []struct{ user, pass string }{
		{"cp", sentinelPassword}, {"c:p", sentinelPassword}, {"cp", "short"}, {"cp", strings.Repeat("a", 72)},
		{"cp", strings.Repeat("a", 73)}, {"cp", "has-\x01-control-1234567"}, {strings.Repeat("u", 65), sentinelPassword},
	} {
		_, cfgErr := config.Load(func(k string) string {
			return map[string]string{"DATABASE_URL": "postgres://x", "ENV_ENCRYPTION_KEY": key,
				"REGISTRY_USER": c.user, "REGISTRY_PASSWORD": c.pass}[k]
		})
		rtErr := CheckRegistryCredentials(c.user, c.pass)
		if (cfgErr == nil) != (rtErr == nil) {
			t.Errorf("%q/%q: config %v, runtime %v", c.user, c.pass, cfgErr, rtErr)
		}
	}
}
