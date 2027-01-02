package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNoExposedPorts is ExposedPorts' error for an image that EXPOSEs no valid port.
var ErrNoExposedPorts = errors.New("no_exposed_ports_found")

// Limits caps every container we start.
type Limits struct {
	Memory string // e.g. "512m"
	CPUs   string // e.g. "0.5"
	Pids   int
}

// Docker implements the container runtime with the docker CLI.
type Docker struct {
	R          Runner
	Limits     Limits
	Nginx      string // nginx container joined to every project network
	ProbeImage string // small image with sh, nc and cp (busybox)
	// Stack identifies this installation on a shared Docker host (label
	// cp.stack on RunOnce's containers; SweepOneShots removes only its own).
	// "" adds no label and sweeps nothing.
	Stack string
	// Clients picks the docker client config of every command that may
	// contact a registry (Plan 4 P2-7 fix round, SEC-1/SEC-2): Pull, PullTenant,
	// Run and RunOnce's create. nil runs them as the operator and refuses
	// tenant pulls.
	Clients *Clients
}

// run runs `docker args...` in client context k (Clients.Env). The operator
// context is a plain Run; the others need an EnvRunner.
func (d Docker) run(ctx context.Context, k ClientContext, args ...string) (string, error) {
	env, err := d.Clients.Env(k)
	if err != nil {
		return "", err
	}
	if env == nil {
		return d.R.Run(ctx, "", "docker", args...)
	}
	er, ok := d.R.(EnvRunner)
	if !ok {
		return "", errors.New("docker: the runner cannot set a client config")
	}
	return er.RunEnv(ctx, "", env, "docker", args...)
}

type RunSpec struct {
	Image         string
	Name          string
	Network       string
	Aliases       []string
	Labels        map[string]string
	Env           map[string]string
	Cmd           []string // appended after the image
	ContainerPort int
	PublishPort   int      // 0: not published; otherwise bound to 127.0.0.1 only
	Volume        string   // named volume, mounted at VolumeTarget
	VolumeTarget  string   // absolute mount path inside the container (e.g. /data/db for mongo); required with Volume
	CapAdd        []string // capabilities added back after --cap-drop ALL (managed images that drop privileges with gosu)
	Tmpfs         []string // absolute paths mounted as tmpfs (e.g. mongo's /data/configdb, so no anonymous volume is created)
	// Restart is docker's restart policy (Plan 4 Task 10): "" (the default,
	// unless-stopped), "unless-stopped", "no" or "on-failure:N" with N from 1
	// to 100. RunOnce ignores it (a one-shot container is --rm).
	Restart string
	// Tenant marks a tenant-chosen image (an image service's, Plan 4 P2-7):
	// `docker run`/`docker create`, which pull a missing image themselves,
	// then run in the tenant client context (SEC-2), and the container gets
	// empty overrides of the worker's own labels (SEC-6) like every tenant
	// container.
	Tenant bool
}

// restartRE is every Restart value RunSpec accepts besides "".
var restartRE = regexp.MustCompile(`^(unless-stopped|no|on-failure:([1-9][0-9]?|100))$`)

// restartFlag is the --restart value of s.
func (s RunSpec) restartFlag() string {
	if s.Restart == "" {
		return "unless-stopped"
	}
	return s.Restart
}

// Pull pulls a worker-chosen image: a REGISTRY_HOST reference (built
// images) in the registry context, anything else (managed databases,
// PROBE_IMAGE) in the operator context. An image service's image goes
// through PullTenant.
func (d Docker) Pull(ctx context.Context, image string) error {
	if err := checkImage(image); err != nil {
		return err
	}
	_, err := d.run(ctx, d.Clients.Context(image, false), "pull", image)
	return err
}

// PullTenant pulls a tenant-chosen image (an image service's) in the tenant
// context: no credentials at all, so neither the operator's logins nor the
// internal registry's can be offered to it (SEC-1/SEC-2).
func (d Docker) PullTenant(ctx context.Context, image string) error {
	if err := checkImage(image); err != nil {
		return err
	}
	_, err := d.run(ctx, ClientTenant, "pull", image)
	return err
}

// RepoDigests lists the local image's repository digests
// ("<name>@sha256:<hex>"; Plan 4 P2-7 pins an image service's deployment to
// one). An image without any (built locally, never pulled) yields none.
func (d Docker) RepoDigests(ctx context.Context, image string) ([]string, error) {
	if err := checkImage(image); err != nil {
		return nil, err
	}
	out, err := d.R.Run(ctx, "", "docker", "image", "inspect", image, "--format", "{{json .RepoDigests}}")
	if err != nil {
		return nil, err
	}
	out = strings.TrimSpace(out)
	if out == "" || out == "null" {
		return nil, nil
	}
	var digests []string
	if err := json.Unmarshal([]byte(out), &digests); err != nil {
		return nil, fmt.Errorf("parse repo digests: %w", err)
	}
	return digests, nil
}

// DetectContainerPort returns the lowest port the image EXPOSEs.
func (d Docker) DetectContainerPort(ctx context.Context, image string) (int, error) {
	ports, err := d.ExposedPorts(ctx, image)
	if err != nil {
		return 0, err
	}
	return ports[0], nil
}

// ExposedPorts returns the image's EXPOSEd ports, sorted and without
// duplicates (tcp and udp of one number count once). An image that exposes
// none is an error.
func (d Docker) ExposedPorts(ctx context.Context, image string) ([]int, error) {
	if err := checkImage(image); err != nil {
		return nil, err
	}
	out, err := d.R.Run(ctx, "", "docker", "image", "inspect", image, "--format", "{{json .Config.ExposedPorts}}")
	if err != nil {
		return nil, err
	}
	return parseExposedPorts(out)
}

func parseExposedPorts(raw string) ([]int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil, ErrNoExposedPorts
	}
	var exposed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &exposed); err != nil {
		return nil, fmt.Errorf("parse exposed ports: %w", err)
	}
	// The keys come from the image config, which the image author controls:
	// keep only plain 1..65535 numbers (SEC-1, Plan 4 Task 8).
	var ports []int
	for k := range exposed {
		if p, ok := ParsePort(strings.SplitN(k, "/", 2)[0]); ok {
			ports = append(ports, p)
		}
	}
	if len(ports) == 0 {
		return nil, ErrNoExposedPorts
	}
	slices.Sort(ports)
	return slices.Compact(ports), nil
}

// ParsePort accepts only ASCII digits (no sign, space or "+"; at most 5)
// with a value from 1 to 65535. It is the one port rule for EXPOSE keys and
// a service's PORT variable.
func ParsePort(v string) (int, bool) {
	if v == "" || len(v) > 5 || strings.TrimLeft(v, "0123456789") != "" {
		return 0, false
	}
	p, err := strconv.Atoi(v)
	return p, err == nil && p >= 1 && p <= 65535
}

// Run replaces any container with the same name and starts a new one
// detached. It returns the container ID.
func (d Docker) Run(ctx context.Context, s RunSpec) (string, error) {
	if err := s.validate(); err != nil {
		return "", err
	}
	envFile, err := writeEnvFile(s.Env)
	if err != nil {
		return "", err
	}
	if envFile != "" {
		defer os.Remove(envFile)
	}
	if err := d.Remove(ctx, s.Name); err != nil {
		return "", err
	}
	out, err := d.run(ctx, d.Clients.Context(s.Image, s.Tenant), d.runArgs(s, envFile)...)
	return strings.TrimSpace(out), err
}

// limitArgs caps memory, CPU and pids for every container we start,
// including the short-lived helper containers.
func (d Docker) limitArgs() []string {
	return []string{"--memory", d.Limits.Memory, "--cpus", d.Limits.CPUs, "--pids-limit", strconv.Itoa(d.Limits.Pids)}
}

// ErrInvalidSpec marks a RunSpec that can never succeed (bad names, env keys or
// values, paths). Retrying will not help, so activities map it to a
// non-retryable error.
var ErrInvalidSpec = errors.New("invalid run spec")

// ErrNoSuchNetwork is returned by AttachNginx when the network does not exist.
var ErrNoSuchNetwork = errors.New("no such network")

// validate rejects a spec before any docker call is made. Errors wrap
// ErrInvalidSpec and name keys, never values.
func (s RunSpec) validate() error {
	if err := s.check(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSpec, err)
	}
	return nil
}

func (s RunSpec) check() error {
	if err := checkImage(s.Image); err != nil {
		return err
	}
	if err := checkName("container", s.Name); err != nil {
		return err
	}
	if err := checkName("network", s.Network); err != nil {
		return err
	}
	for _, a := range s.Aliases {
		if err := checkAlias(a); err != nil {
			return err
		}
	}
	if s.PublishPort > 0 && s.ContainerPort <= 0 {
		return errors.New("PublishPort needs a ContainerPort")
	}
	if err := validateEnv(s.Env); err != nil {
		return err
	}
	if s.Volume != "" {
		if err := checkName("volume", s.Volume); err != nil {
			return err
		}
		if err := checkContainerPath("volume target", s.VolumeTarget); err != nil {
			return err
		}
	}
	for _, p := range s.Tmpfs {
		if err := checkContainerPath("tmpfs path", p); err != nil {
			return err
		}
	}
	for _, c := range s.CapAdd {
		if !allowedCaps[c] {
			return fmt.Errorf("capability %q is not allowed", c)
		}
	}
	if s.Restart != "" && !restartRE.MatchString(s.Restart) {
		return fmt.Errorf("restart policy %.40q is not allowed", s.Restart)
	}
	return nil
}

// allowedCaps is the union of the managed-database and static-site sets
// (spec section 5); anything else is refused before docker is called.
var allowedCaps = map[string]bool{
	"CHOWN": true, "SETUID": true, "SETGID": true,
	"DAC_OVERRIDE": true, "DAC_READ_SEARCH": true, "NET_BIND_SERVICE": true,
}

// envKeyRE and maxEnvKeyLen follow what `docker run --env-file` accepts (dash,
// dot and a leading digit included); Node passed such keys as `-e KEY=VALUE`,
// so existing services use them. The charset still excludes `=`, `#`,
// whitespace, NUL and newlines, so a key cannot start a comment, split a line
// or smuggle a second variable.
var envKeyRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

const maxEnvKeyLen = 256

// MaxEnvValueBytes is the longest variable value: the API refuses a longer
// written value, and the worker refuses a value that grows past it once its
// references are resolved (Plan 4 P2-6 SEC-1). A PEM key is a few KiB.
const MaxEnvValueBytes = 32 << 10

// MaxResolvedEnvBytes caps a deployment's whole env once references are
// resolved (sum of len(key)+len(value)+2 over every variable; P2-6 SEC-1).
const MaxResolvedEnvBytes = 1 << 20

// ValidEnvKey is the one rule for an env var name: the API checks it on write
// and validateEnv checks it again before the worker writes the env file.
func ValidEnvKey(k string) bool { return len(k) <= maxEnvKeyLen && envKeyRE.MatchString(k) }

// validateEnv keeps the env file well-formed: one KEY=VALUE per line. Errors
// name the key only; values can be secrets.
func validateEnv(env map[string]string) error {
	for _, k := range sortedKeys(env) {
		if !ValidEnvKey(k) {
			return fmt.Errorf("env var %q: name must match %s and be at most %d bytes", k, envKeyRE, maxEnvKeyLen)
		}
		v := env[k]
		if strings.ContainsAny(v, "\n\r") || !utf8.ValidString(v) {
			return fmt.Errorf("env var %q: value must be valid UTF-8 without line breaks", k)
		}
	}
	return nil
}

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// checkName guards container, network, volume and alias names (SEC-5):
// a name docker could read as a flag or a host path is rejected.
func checkName(what, n string) error {
	if !nameRE.MatchString(n) {
		return fmt.Errorf("invalid %s name %q", what, n)
	}
	return nil
}

func checkImage(img string) error {
	if img == "" || strings.HasPrefix(img, "-") {
		return fmt.Errorf("invalid image %q", img)
	}
	return nil
}

// checkHostDir requires an absolute host path without ':' (a mount separator).
func checkHostDir(dir string) error {
	if !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
		return fmt.Errorf("host dir %q must be an absolute path without ':'", dir)
	}
	return nil
}

// checkContainerPath requires an absolute path without ':' (which docker
// would read as a mount-option separator).
func checkContainerPath(what, p string) error {
	if !path.IsAbs(p) || strings.Contains(p, ":") {
		return fmt.Errorf("%s %q must be an absolute path without ':'", what, p)
	}
	return nil
}

func (d Docker) runArgs(s RunSpec, envFile string) []string {
	args := []string{"run", "-d", "--name", s.Name, "--network", s.Network}
	for _, a := range s.Aliases {
		args = append(args, "--network-alias", a)
	}
	args = append(args, d.limitArgs()...)
	// Tenant code runs here: no capabilities beyond the explicit CapAdd, and no
	// privilege gain through setuid binaries (T21 requirement).
	args = append(args, "--cap-drop", "ALL")
	for _, c := range s.CapAdd {
		args = append(args, "--cap-add", c)
	}
	args = append(args, "--security-opt", "no-new-privileges")
	args = append(args, "--restart", s.restartFlag())
	labels := tenantLabelOverrides()
	for k, v := range s.Labels {
		labels[k] = v
	}
	for _, k := range sortedKeys(labels) {
		args = append(args, "--label", k+"="+labels[k])
	}
	if s.PublishPort > 0 {
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", s.PublishPort, s.ContainerPort))
	}
	if s.Volume != "" {
		args = append(args, "-v", s.Volume+":"+s.VolumeTarget)
	}
	for _, p := range s.Tmpfs {
		args = append(args, "--tmpfs", p)
	}
	if envFile != "" {
		args = append(args, "--env-file", envFile)
	}
	args = append(args, s.Image)
	return append(args, s.Cmd...)
}

// tenantLabelOverrides are empty values for the labels the worker and
// compose act on (Plan 4 P2-7 fix round, SEC-6): a container inherits its
// image's LABELs, so without them an image carrying cp.oneshot=true and this
// stack's cp.stack would be removed by the startup sweep, and
// com.docker.compose.* would confuse an operator's compose commands. The
// worker's own one-shot containers set their real values over these.
func tenantLabelOverrides() map[string]string {
	return map[string]string{
		LabelOneShot: "", LabelStack: "",
		"com.docker.compose.project": "", "com.docker.compose.service": "",
	}
}

// writeEnvFile writes KEY=VALUE lines to a 0600 temp file, so values never
// appear in the docker command line. It returns "" when env is empty.
func writeEnvFile(env map[string]string) (string, error) {
	if len(env) == 0 {
		return "", nil
	}
	var b strings.Builder
	for _, k := range sortedKeys(env) {
		b.WriteString(k + "=" + env[k] + "\n") // validated by validateEnv
	}
	f, err := os.CreateTemp("", envFilePrefix+"*")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		_ = os.Remove(f.Name()) // best effort; the startup sweep removes a leftover
		return "", err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = os.Remove(f.Name()) // best effort; the startup sweep removes a leftover
		return "", err
	}
	return f.Name(), nil
}

// Remove force-removes a container; a missing container is not an error.
// Its anonymous volumes are kept (Node-era recovery, backlog P1 T16 STAFF-1).
func (d Docker) Remove(ctx context.Context, name string) error {
	return d.remove(ctx, name, false)
}

// RemoveWithVolumes is Remove plus the container's anonymous volumes
// (`docker rm -f -v`; Plan 4 P2-7 fix round, SEC-3): an image service's
// VOLUME directives would otherwise leave one orphan volume per deploy.
// Named volumes (cp-vol-*) are never removed by -v.
func (d Docker) RemoveWithVolumes(ctx context.Context, name string) error {
	return d.remove(ctx, name, true)
}

func (d Docker) remove(ctx context.Context, name string, anonVolumes bool) error {
	if err := checkName("container", name); err != nil {
		return err
	}
	args := []string{"rm", "-f"}
	if anonVolumes {
		args = append(args, "-v")
	}
	_, err := d.R.Run(ctx, "", "docker", append(args, name)...)
	if err != nil && !errContains(err, "no such container") {
		return err
	}
	return nil
}

// EnsureNetwork creates the network if needed and attaches nginx to it.
func (d Docker) EnsureNetwork(ctx context.Context, name string) error {
	if err := checkName("network", name); err != nil {
		return err
	}
	if _, err := d.R.Run(ctx, "", "docker", "network", "inspect", name); err != nil {
		_, err := d.R.Run(ctx, "", "docker", "network", "create", "--driver", "bridge", "--label", "cp.managed=true", name)
		if err != nil && !strings.Contains(err.Error(), "already exists") {
			return err
		}
	}
	if d.Nginx == "" {
		return nil
	}
	_, err := d.R.Run(ctx, "", "docker", "network", "connect", name, d.Nginx)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

// AttachNginx connects the nginx container to an existing network. Unlike
// EnsureNetwork it never creates the network: the worker's startup reconcile
// uses it to restore attachments lost when nginx was recreated (STAFF-1), and
// a network that no longer exists has nothing to route to. Already connected
// is success.
func (d Docker) AttachNginx(ctx context.Context, name string) error {
	if err := checkName("network", name); err != nil {
		return err
	}
	if d.Nginx == "" {
		return errors.New("attach nginx: no nginx container configured")
	}
	_, err := d.R.Run(ctx, "", "docker", "network", "connect", name, d.Nginx)
	switch {
	case err == nil || strings.Contains(err.Error(), "already exists"):
		return nil
	case errContains(err, "network "+name+" not found"):
		return fmt.Errorf("%w: %s", ErrNoSuchNetwork, name)
	}
	return err
}

func (d Docker) VolumeExists(ctx context.Context, name string) bool {
	if checkName("volume", name) != nil {
		return false
	}
	_, err := d.R.Run(ctx, "", "docker", "volume", "inspect", name)
	return err == nil
}

func (d Docker) CreateVolume(ctx context.Context, name string) error {
	if err := checkName("volume", name); err != nil {
		return err
	}
	_, err := d.R.Run(ctx, "", "docker", "volume", "create", "--label", "cp.managed=true", name)
	return err
}

// CopyIntoVolume copies hostDir into the volume once. A marker file makes
// repeated calls (activity retries, later deploys) no-ops.
func (d Docker) CopyIntoVolume(ctx context.Context, hostDir, volume string) error {
	if err := checkHostDir(hostDir); err != nil {
		return err
	}
	if err := checkName("volume", volume); err != nil {
		return err
	}
	// Root inside the helper must read Node-written 0600/0700 files owned by
	// other uids and preserve their ownership; nothing else is added back.
	args := append([]string{"run", "--rm", "--network", "none"}, d.limitArgs()...)
	args = append(args, "--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE",
		"--cap-add", "DAC_READ_SEARCH", "--cap-add", "FOWNER", "--security-opt", "no-new-privileges",
		"-v", hostDir+":/from:ro", "-v", volume+":/to", d.ProbeImage,
		"sh", "-c", "[ -f /to/.cp-migrated ] || (cp -a /from/. /to/ && touch /to/.cp-migrated)")
	_, err := d.R.Run(ctx, "", "docker", args...)
	return err
}

// ErrNoAnswer is Probe's error when the probe ran and nothing accepted the
// connection (nc exited 1). Other errors mean the probe itself failed.
var ErrNoAnswer = errors.New("nothing answered")

// probeTimeout bounds one Probe (a busybox start plus nc's 2 s), so a slow
// daemon cannot stretch a WaitHealthy round past its heartbeat timeout.
const probeTimeout = 10 * time.Second

// Probe checks that host:port accepts TCP connections from inside network.
func (d Docker) Probe(ctx context.Context, network, host string, port int) error {
	if err := checkName("network", network); err != nil {
		return err
	}
	if err := checkName("host", host); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	args := append([]string{"run", "--rm", "--network", network}, d.limitArgs()...)
	args = append(args, "--cap-drop", "ALL", "--security-opt", "no-new-privileges", d.ProbeImage, "nc", "-z", "-w", "2", host, strconv.Itoa(port))
	_, err := d.R.Run(ctx, "", "docker", args...)
	// docker run exits with the command's code; its own failures are 125-127.
	var xe *ExitError
	if errors.As(err, &xe) && xe.Code == 1 && ctx.Err() == nil {
		return fmt.Errorf("port %d: %w", port, ErrNoAnswer)
	}
	return err
}

// execTimeout bounds one Exec (a ready command answers in well under a second
// once the database is up), so a WaitHealthy round stays inside its heartbeat.
const execTimeout = 10 * time.Second

// Exec runs cmd in the running container with docker exec (argv only, never
// a shell on the host) and reports whether it exited 0 (Plan 4 P2-4, a managed
// database's ready command). The output is discarded and a failure carries
// only the exit code: the command's output is the database's own text.
func (d Docker) Exec(ctx context.Context, container string, cmd []string) error {
	if err := checkName("container", container); err != nil {
		return err
	}
	if len(cmd) == 0 {
		return errors.New("exec: empty command")
	}
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	_, err := d.R.Run(ctx, "", "docker", append([]string{"exec", container}, cmd...)...)
	if err == nil {
		return nil
	}
	var xe *ExitError
	if errors.As(err, &xe) {
		return fmt.Errorf("exec in %s: exit %d", container, xe.Code)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("exec in %s: %w", container, ctx.Err())
	}
	return fmt.Errorf("exec in %s failed", container)
}

// HTTPStatusError is HTTPProbe's error when the app answered with a status
// that is not 2xx (after the redirects busybox wget follows). Only the code is
// kept: the reason phrase is the app's own text.
type HTTPStatusError struct{ Code int }

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("answered HTTP %d", e.Code) }

// wgetStatusRE finds the status code in busybox wget's "server returned
// error: HTTP/1.1 404 Not Found".
var wgetStatusRE = regexp.MustCompile(`server returned error: HTTP/\d(?:\.\d)? (\d{3})`)

// maxHealthPathBytes matches svcconfig's healthcheckPath limit.
const maxHealthPathBytes = 512

// checkHealthPath requires a path that starts with "/" and is printable ASCII
// without spaces (svcconfig.Validate's rule, checked again here because the
// value arrives as workflow input).
func checkHealthPath(p string) error {
	if !strings.HasPrefix(p, "/") || len(p) > maxHealthPathBytes {
		return fmt.Errorf("invalid health check path")
	}
	for i := 0; i < len(p); i++ {
		if p[i] <= 0x20 || p[i] >= 0x7f {
			return fmt.Errorf("invalid health check path")
		}
	}
	return nil
}

// HTTPProbe checks that http://host:port<path> answers with a 2xx status
// from inside network (Plan 4 Task 10). busybox wget runs in a probe
// container (nobody, read-only, no capabilities, the usual limits, its own
// timeout). The URL is one argv element built from a fixed authority, so the
// path ("//evil.com", "/@evil.com") stays a path, and no shell is involved.
// wget follows redirects the app chooses; the probe container is on the
// service's own project network only, so a redirect reaches nothing the app
// could not reach itself.
//
// Errors: ErrNoAnswer (wrapped, naming the port) when nothing gave an HTTP
// answer (refused, timed out, not HTTP); *HTTPStatusError when it answered
// with another status; anything else is the probe itself failing.
func (d Docker) HTTPProbe(ctx context.Context, network, host string, port int, path string) error {
	if err := checkName("network", network); err != nil {
		return err
	}
	if err := checkName("host", host); err != nil {
		return err
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid port %d", port)
	}
	if err := checkHealthPath(path); err != nil {
		return err
	}
	name, err := probeName()
	if err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	url := "http://" + host + ":" + strconv.Itoa(port) + path
	args := append([]string{"run", "--rm", "--name", name, "--label", LabelOneShot + "=probe", "--network", network}, d.limitArgs()...)
	// busybox wget's -T is per header line: an app that drips lines keeps it
	// alive. timeout (as a child of --init, so the signal is delivered) caps
	// the whole request (fix round 1, SEC-1).
	args = append(args, "--init", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only", "--user", "65534:65534",
		d.ProbeImage, "timeout", "-s", "KILL", strconv.Itoa(httpProbeLimitSeconds), "wget", "-q", "-T", "2", "--spider", url)
	_, err = d.R.Run(pctx, "", "docker", args...)
	if pctx.Err() != nil {
		// The killed client leaves the container running: remove it. Bounded
		// short (R2-5): the container ends by itself within the 8 s limit
		// anyway (--rm), and WaitHealthy's heartbeat budget counts this.
		rmCtx, rmCancel := context.WithTimeout(context.WithoutCancel(ctx), probeRemoveTimeout)
		defer rmCancel()
		_ = d.Remove(rmCtx, name)
		return err
	}
	var xe *ExitError
	if errors.As(err, &xe) && (xe.Code == 1 || xe.Code == 137 || xe.Code == 143) {
		if m := wgetStatusRE.FindStringSubmatch(xe.Stderr); xe.Code == 1 && m != nil {
			code, _ := strconv.Atoi(m[1])
			return fmt.Errorf("port %d: %w", port, &HTTPStatusError{Code: code})
		}
		return fmt.Errorf("port %d: %w", port, ErrNoAnswer) // refused, no HTTP answer, or not in time
	}
	return err
}

// httpProbeLimitSeconds caps one HTTP probe request inside its container,
// below probeTimeout; probeRemoveTimeout bounds the rm after a timed-out
// probe.
const (
	httpProbeLimitSeconds = 8
	probeRemoveTimeout    = 5 * time.Second
)

// probeName is a fresh name for an HTTP probe container, so it can be
// removed when the docker client is killed.
func probeName() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "cp-probe-" + hex.EncodeToString(b), nil
}

// listeningPortsTimeout bounds one ListeningPorts call (a busybox start and
// two small reads).
const listeningPortsTimeout = 15 * time.Second

// readProcNetTCP is the probe container's command. It is a constant: nothing
// from the tenant reaches it. tcp6 is missing on hosts without IPv6.
const readProcNetTCP = "cat /proc/net/tcp; cat /proc/net/tcp6 2>/dev/null; true"

// ListeningPorts returns what the container listens on: the reachable TCP
// ports and, apart, its loopback-only sockets (ParseListening). It never runs
// anything inside the tenant
// container: a probe container from ProbeImage joins the container's network
// namespace and reads /proc/net/tcp{,6}, which show that namespace's sockets.
// The probe runs as nobody, read-only, with no capabilities, the usual limits
// and a timeout; its output is bounded by the runner and parsed as data.
func (d Docker) ListeningPorts(ctx context.Context, containerName string) (Listening, error) {
	if err := checkName("container", containerName); err != nil {
		return Listening{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, listeningPortsTimeout)
	defer cancel()
	args := append([]string{"run", "--rm", "--network", "container:" + containerName}, d.limitArgs()...)
	args = append(args, "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--read-only", "--user", "65534:65534",
		d.ProbeImage, "sh", "-c", readProcNetTCP)
	out, err := d.R.Run(ctx, "", "docker", args...)
	if err != nil {
		return Listening{}, err
	}
	return ParseListening(out), nil
}

// IsRunning reports whether the container exists and is running.
func (d Docker) IsRunning(ctx context.Context, id string) (bool, error) {
	if err := checkName("container", id); err != nil {
		return false, err
	}
	out, err := d.R.Run(ctx, "", "docker", "inspect", "-f", "{{.State.Running}}", id)
	if err != nil {
		if errContains(err, "no such object") {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(out) == "true", nil
}

// ContainerState is the part of a container's state WaitHealthy watches.
type ContainerState struct {
	Exists       bool
	Running      bool
	Restarting   bool // in the restart policy's back-off (Running may still read true)
	RestartCount int
	ExitCode     int // of the last exit; 0 while the container runs
}

// stateTimeout bounds one State call (a docker inspect).
const stateTimeout = 10 * time.Second

// State inspects the container. A missing container is State{} (Exists
// false) with no error. Plan 4 Task 9 fix round 2 (R2-2): with a restart
// policy Docker reports Running=true through a crash loop, so callers also
// read Restarting and RestartCount.
func (d Docker) State(ctx context.Context, name string) (ContainerState, error) {
	if err := checkName("container", name); err != nil {
		return ContainerState{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, stateTimeout)
	defer cancel()
	out, err := d.R.Run(ctx, "", "docker", "inspect", "-f", "{{.State.Running}} {{.State.Restarting}} {{.RestartCount}} {{.State.ExitCode}}", name)
	if err != nil {
		if errContains(err, "no such object") {
			return ContainerState{}, nil
		}
		return ContainerState{}, err
	}
	f := strings.Fields(out)
	if len(f) != 4 {
		return ContainerState{}, fmt.Errorf("docker inspect: unexpected state %.80q", strings.TrimSpace(out))
	}
	n, err := strconv.Atoi(f[2])
	if err != nil || n < 0 {
		return ContainerState{}, fmt.Errorf("docker inspect: unexpected restart count %.20q", f[2])
	}
	code, err := strconv.Atoi(f[3])
	if err != nil {
		return ContainerState{}, fmt.Errorf("docker inspect: unexpected exit code %.20q", f[3])
	}
	return ContainerState{Exists: true, Running: f[0] == "true", Restarting: f[1] == "true", RestartCount: n, ExitCode: code}, nil
}

// errContains reports whether err's message contains substr, ignoring case.
// Docker's wording changes case between versions ("No such object" before,
// "no such object" in Docker 29).
func errContains(err error, substr string) bool {
	return strings.Contains(strings.ToLower(err.Error()), strings.ToLower(substr))
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// NewLimits builds Limits and rejects values docker would read as "no limit"
// or fail on late: an empty memory or CPU setting, or Pids below 1
// (--pids-limit 0 means unlimited). A zero-value Limits struct has the same
// problem, so production code constructs it here.
func NewLimits(memory, cpus string, pids int) (Limits, error) {
	if strings.TrimSpace(memory) == "" {
		return Limits{}, errors.New("runtime: container memory limit is empty")
	}
	if strings.TrimSpace(cpus) == "" {
		return Limits{}, errors.New("runtime: container CPU limit is empty")
	}
	if pids < 1 {
		return Limits{}, fmt.Errorf("runtime: container pids limit must be at least 1, got %d", pids)
	}
	return Limits{Memory: memory, CPUs: cpus, Pids: pids}, nil
}

// Validate runs the same checks Run performs before any docker call, so callers
// can fail fast before slow steps such as an image pull. Errors wrap
// ErrInvalidSpec and name keys, never values.
func (s RunSpec) Validate() error { return s.validate() }

// RemoveVolume deletes the data volume cp-vol-<serviceId>; a missing volume is
// not an error. Any other name is refused without running docker.
func (d Docker) RemoveVolume(ctx context.Context, name string) error {
	// Only a service data volume (cp-vol-<serviceId>) may be removed here, so a
	// bug elsewhere can never name another volume (cp_pgdata, a registry volume).
	id, ok := strings.CutPrefix(name, "cp-vol-")
	if !ok || !ValidServiceID(id) {
		return fmt.Errorf("refusing to remove volume %q: not a service data volume", name)
	}
	if err := checkName("volume", name); err != nil {
		return err
	}
	_, err := d.R.Run(ctx, "", "docker", "volume", "rm", "-f", name)
	if err != nil && !errContains(err, "no such volume") {
		return err
	}
	return nil
}

var containerIDRE = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// RemoveServiceContainers force-removes every container (running or not)
// carrying the label cp.serviceId=<serviceID>. That label is set only on
// containers this worker created, so nothing else on the host is touched.
// It catches containers that no Deployment row points at (a deploy cancelled
// after the container started). Idempotent.
func (d Docker) RemoveServiceContainers(ctx context.Context, serviceID string) error {
	return d.removeServiceContainers(ctx, serviceID, false)
}

// RemoveServiceContainersWithVolumes is RemoveServiceContainers with
// `docker rm -f -v` (an image service's teardown, SEC-3).
func (d Docker) RemoveServiceContainersWithVolumes(ctx context.Context, serviceID string) error {
	return d.removeServiceContainers(ctx, serviceID, true)
}

func (d Docker) removeServiceContainers(ctx context.Context, serviceID string, anonVolumes bool) error {
	if !ValidServiceID(serviceID) {
		return fmt.Errorf("invalid service id %q", serviceID)
	}
	out, err := d.R.Run(ctx, "", "docker", "ps", "-a", "-q", "--filter", "label=cp.serviceId="+serviceID)
	if err != nil {
		return err
	}
	for _, id := range strings.Fields(out) {
		if !containerIDRE.MatchString(id) {
			return fmt.Errorf("docker ps returned an unexpected container id %q", id)
		}
		args := []string{"rm", "-f"}
		if anonVolumes {
			args = append(args, "-v")
		}
		if _, err := d.R.Run(ctx, "", "docker", append(args, id)...); err != nil && !errContains(err, "no such container") {
			return err
		}
	}
	return nil
}
