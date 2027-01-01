package workflows

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/runtime"
)

// Plan 4 P2-7 fix round, SEC-1 acceptance (CTO ruling 1): real Docker,
// throwaway containers only (own names and loopback ports, removed in
// cleanup; never cp_registry). Needs registry:2 and busybox:1.36 locally.

// testRegistry is a throwaway registry:2 on 127.0.0.1:<port>.
type testRegistry struct {
	Host     string // "127.0.0.1:<port>"
	User     string
	Password string // "" for an open registry
}

func randHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// dockerCmd runs docker in the operator context (the test's own setup and
// checks), returning trimmed combined output.
func dockerCmd(args ...string) (string, error) {
	out, err := exec.Command("docker", args...).CombinedOutput() // #nosec G204 -- fixed docker subcommands of a test
	return strings.TrimSpace(string(out)), err
}

func needLocalImages(t *testing.T, images ...string) {
	t.Helper()
	if testing.Short() {
		t.Skip("real Docker: skipped under -short")
	}
	for _, img := range images {
		if _, err := dockerCmd("image", "inspect", img); err != nil {
			t.Skipf("%s must be local", img)
		}
	}
}

// startRegistry runs a registry:2 container, with htpasswd auth when auth
// is set (the htpasswd file comes from runtime.HTPasswdLine, as in the
// compose stacks), and waits until it answers. Cleanup removes it and its
// anonymous volume.
func startRegistry(t *testing.T, auth bool) testRegistry {
	t.Helper()
	name := "cp-it-reg-" + randHex(t, 6)
	port := freePort(t)
	r := testRegistry{Host: "127.0.0.1:" + strconv.Itoa(port)}
	args := []string{"run", "-d", "--name", name, "-p", r.Host + ":5000", "--label", "cp.it=registry-auth"}
	if auth {
		r.User, r.Password = "cp-it", randHex(t, 16)
		dir := t.TempDir()
		line, err := runtime.HTPasswdLine(r.User, r.Password)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "htpasswd"), line, 0o644); err != nil { // #nosec G306 -- read by the registry container
			t.Fatal(err)
		}
		args = append(args, "-v", dir+":/auth:ro", "-e", "REGISTRY_AUTH=htpasswd",
			"-e", "REGISTRY_AUTH_HTPASSWD_REALM=cp-it", "-e", "REGISTRY_AUTH_HTPASSWD_PATH=/auth/htpasswd")
	}
	if out, err := dockerCmd(append(args, "registry:2")...); err != nil {
		t.Fatalf("start registry: %v %s", err, out)
	}
	t.Cleanup(func() { _, _ = dockerCmd("rm", "-f", "-v", name) })
	deadline := time.Now().Add(30 * time.Second)
	for {
		resp, err := http.Get("http://" + r.Host + "/v2/") // #nosec G107 -- loopback test registry
		if err == nil {
			resp.Body.Close()
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("registry %s did not answer: %v", r.Host, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// newTestClients builds runtime.Clients for registry r (its credentials,
// or user/password overrides when given).
func newTestClients(t *testing.T, r testRegistry, user, password string) *runtime.Clients {
	t.Helper()
	c, err := runtime.NewClients(context.Background(), runtime.ExecRunner{}, runtime.ClientsOptions{
		RegistryHost: r.Host, User: user, Password: password, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// redirectorSource answers the registry API's ping and 307s every manifest
// and blob request for attacker/x to the same path of victim/app on the host
// named in /t/target (re-read per request, so the test can switch it): SEC-1's
// reproduction. It runs in a container because the daemon (Docker Desktop's
// VM) reaches published container ports on 127.0.0.1, not host listeners.
const redirectorSource = `package main

import (
	"net/http"
	"os"
	"strings"
)

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
			w.WriteHeader(http.StatusOK)
			return
		}
		rest, ok := strings.CutPrefix(r.URL.Path, "/v2/attacker/x/")
		if !ok || !(strings.HasPrefix(rest, "manifests/") || strings.HasPrefix(rest, "blobs/")) {
			http.NotFound(w, r)
			return
		}
		target, err := os.ReadFile("/t/target")
		if err != nil {
			http.Error(w, "no target", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, "http://"+strings.TrimSpace(string(target))+"/v2/victim/app/"+rest, http.StatusTemporaryRedirect)
	})
	_ = http.ListenAndServe(":8080", nil)
}
`

// redirector builds redirectorSource for the daemon's platform, runs it in a
// busybox container on 127.0.0.1:<port> and returns that address and a
// function that sets the redirect target.
func redirector(t *testing.T) (addr string, setTarget func(string)) {
	t.Helper()
	arch, err := dockerCmd("version", "-f", "{{.Server.Arch}}")
	if err != nil {
		t.Fatalf("docker version: %v %s", err, arch)
	}
	src, bin, tdir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte(redirectorSource), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "go.mod"), []byte("module redirector\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-o", filepath.Join(bin, "redirector"), ".") // #nosec G204 -- fixed test build
	build.Dir = src
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0", "GOFLAGS=-mod=mod", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build redirector: %v %s", err, out)
	}
	setTarget = func(host string) {
		if err := os.WriteFile(filepath.Join(tdir, "target"), []byte(host), 0o644); err != nil { // #nosec G306 -- read by the test container
			t.Fatal(err)
		}
	}
	setTarget("127.0.0.1:1")
	name := "cp-it-redir-" + randHex(t, 6)
	addr = "127.0.0.1:" + strconv.Itoa(freePort(t))
	if out, err := dockerCmd("run", "-d", "--name", name, "-p", addr+":8080", "--label", "cp.it=registry-auth",
		"-v", bin+":/r:ro", "-v", tdir+":/t:ro", "busybox:1.36", "/r/redirector"); err != nil {
		t.Fatalf("start redirector: %v %s", err, out)
	}
	t.Cleanup(func() { _, _ = dockerCmd("rm", "-f", name) })
	deadline := time.Now().Add(20 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/v2/") // #nosec G107 -- loopback test server
		if err == nil {
			resp.Body.Close()
			return addr, setTarget
		}
		if time.Now().After(deadline) {
			t.Fatalf("redirector did not answer: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func TestRegistryRedirectAttackRealDocker(t *testing.T) {
	needLocalImages(t, "registry:2", "busybox:1.36")
	ctx := context.Background()
	authReg := startRegistry(t, true)
	openReg := startRegistry(t, false)
	clients := newTestClients(t, authReg, authReg.User, authReg.Password)
	docker := runtime.Docker{R: runtime.ExecRunner{}, Clients: clients}

	// The victim's built image: busybox plus a marker file, in both registries.
	src := "cp-it-victim-" + randHex(t, 6)
	if out, err := dockerCmd("run", "--name", src, "busybox:1.36", "sh", "-c", "echo victim-marker > /victim.txt"); err != nil {
		t.Fatalf("victim container: %v %s", err, out)
	}
	t.Cleanup(func() { _, _ = dockerCmd("rm", "-f", src) })
	authRef, openRef := authReg.Host+"/victim/app:main", openReg.Host+"/victim/app:main"
	if out, err := dockerCmd("commit", src, authRef); err != nil {
		t.Fatalf("commit: %v %s", err, out)
	}
	victimID, err := dockerCmd("image", "inspect", "-f", "{{.Id}}", authRef)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := dockerCmd("tag", authRef, openRef); err != nil {
		t.Fatalf("tag: %v %s", err, out)
	}
	// Pushed through the registry context (the worker's own push path); the
	// open registry takes an anonymous push in the tenant context.
	if out, err := (runtime.ExecRunner{}).RunEnv(ctx, "", clients.RegistryEnv(), "docker", "push", authRef); err != nil {
		t.Fatalf("push (registry context): %v %s", err, out)
	}
	tenantEnv, err := clients.Env(runtime.ClientTenant)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := (runtime.ExecRunner{}).RunEnv(ctx, "", tenantEnv, "docker", "push", openRef); err != nil {
		t.Fatalf("push (open registry): %v %s", err, out)
	}
	// Only the registries hold it now.
	removeVictim := func() { _, _ = dockerCmd("rmi", "-f", authRef, openRef, victimID) }
	removeVictim()
	t.Cleanup(removeVictim)
	if _, err := dockerCmd("image", "inspect", victimID); err == nil {
		t.Fatal("the victim image is still local after rmi")
	}

	redirAddr, setTarget := redirector(t)
	setTarget(authReg.Host)
	// 127.0.0.1 (the daemon treats loopback registries as plain http); the
	// imageref guard would refuse it, so the test calls runtime.Docker
	// directly, as the ruling says.
	attackRef := redirAddr + "/attacker/x:main"
	t.Cleanup(func() { _, _ = dockerCmd("rmi", "-f", attackRef) })

	attack := func(label string) {
		t.Helper()
		err := docker.PullTenant(ctx, attackRef)
		if err == nil {
			t.Fatalf("%s: the redirected tenant pull succeeded", label)
		}
		t.Logf("%s: daemon answer: %v", label, err)
		if typ, _ := classifyPullError(err.Error()); typ != "ImageNotFound" {
			t.Fatalf("%s: classified %q, want ImageNotFound: %v", label, typ, err)
		}
		if _, err := dockerCmd("image", "inspect", attackRef); err == nil {
			t.Fatalf("%s: the attacker's reference is in the daemon", label)
		}
	}

	// (i) Attack: redirected to the authenticated registry, anonymous, 401.
	attack("attack")
	if _, err := dockerCmd("image", "inspect", victimID); err == nil {
		t.Fatal("attack: the victim image is in the daemon")
	}

	// (ii) Control: the same redirector pointed at an open registry works on
	// this Docker version, so (i) cannot pass vacuously.
	setTarget(openReg.Host)
	if err := docker.PullTenant(ctx, attackRef); err != nil {
		t.Fatalf("control: the redirect to an open registry failed: %v", err)
	}
	if out, err := dockerCmd("run", "--rm", attackRef, "cat", "/victim.txt"); err != nil || out != "victim-marker" {
		t.Fatalf("control: victim file %q %v", out, err)
	}
	_, _ = dockerCmd("rmi", "-f", attackRef)
	removeVictim()

	// (iii) Warm cache: the worker pulls the victim with its credential
	// (registry context), then the attack still fails.
	setTarget(authReg.Host)
	if err := docker.Pull(ctx, authRef); err != nil {
		t.Fatalf("warm: registry-context pull: %v", err)
	}
	attack("attack after a warm cache")

	// (iv) The open-registry check tells the two apart, through dockerd.
	if err := docker.CheckRegistryProtected(ctx); err != nil {
		t.Fatalf("protected registry: %v", err)
	}
	openDocker := runtime.Docker{R: runtime.ExecRunner{}, Clients: newTestClients(t, openReg, "", "")}
	if err := openDocker.CheckRegistryProtected(ctx); !errors.Is(err, runtime.ErrRegistryOpen) {
		t.Fatalf("open registry: %v", err)
	}
	// The worker's startup login check: right and wrong credentials.
	if err := docker.CheckRegistryLogin(ctx); err != nil {
		t.Fatalf("login check: %v", err)
	}
	bad := runtime.Docker{R: runtime.ExecRunner{}, Clients: newTestClients(t, authReg, authReg.User, randHex(t, 16))}
	if err := bad.CheckRegistryLogin(ctx); !errors.Is(err, runtime.ErrRegistryLogin) {
		t.Fatalf("wrong password: %v", err)
	}
	// Anonymous pull of a real repository (tenant context) is refused too.
	if err := docker.PullTenant(ctx, authRef); err == nil {
		t.Fatal("anonymous pull of the victim succeeded")
	}
}

// RR-8 (deviation 1 of the fix round): the tenant config's placeholder entry
// keeps the docker CLI away from the platform credential helper, so a tenant
// pull can never be served the operator's keychain login. Fake
// docker-credential-* helpers first on PATH log every call: a tenant pull
// calls none, while the control (a config of `{}`) does call one, so a
// docker CLI change that would read the helper again is caught here.
func TestTenantConfigNeverCallsACredentialHelperRealDocker(t *testing.T) {
	needLocalImages(t, "registry:2")
	ctx := context.Background()
	reg := startRegistry(t, true)
	clients := newTestClients(t, reg, reg.User, reg.Password)
	docker := runtime.Docker{R: runtime.ExecRunner{}, Clients: clients}

	bin, logDir := t.TempDir(), t.TempDir()
	logFile := filepath.Join(logDir, "helper.log")
	for _, h := range []string{"osxkeychain", "desktop", "pass", "secretservice", "wincred", "ecr-login", "gcloud"} {
		script := "#!/bin/sh\necho \"" + h + " $*\" >> '" + logFile + "'\necho 'credentials not found in native keychain'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, "docker-credential-"+h), []byte(script), 0o700); err != nil { // #nosec G306 -- test helper executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	helperCalls := func() string {
		b, err := os.ReadFile(logFile) // #nosec G304 -- the test's own temp file
		if errors.Is(err, os.ErrNotExist) {
			return ""
		} else if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}

	ref := reg.Host + "/nothing/here:main"
	if err := docker.PullTenant(ctx, ref); err == nil {
		t.Fatal("anonymous pull from the authenticated registry succeeded")
	}
	if calls := helperCalls(); calls != "" {
		t.Fatalf("a tenant pull called a credential helper: %q", calls)
	}

	// Control: with an empty config the CLI falls back to the platform
	// helper, so the check above cannot pass vacuously.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	tenantEnv, err := clients.Env(runtime.ClientTenant)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for k, v := range tenantEnv {
		env[k] = v // DOCKER_HOST: the same daemon
	}
	env["DOCKER_CONFIG"] = empty
	_, _ = (runtime.ExecRunner{}).RunEnv(ctx, "", env, "docker", "pull", ref)
	if calls := helperCalls(); !strings.Contains(calls, " get") {
		t.Fatalf("control: an empty config called no credential helper (%q); the check above proves nothing on this docker CLI", calls)
	}
}
