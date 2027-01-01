package runtime

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"infrapilot/internal/testutil"
)

// Plan 4 Task 10: the restart policy reaches docker run, and only the forms
// RunSpec accepts.
func TestRunRestartFlag(t *testing.T) {
	for _, c := range []struct{ restart, want string }{
		{"", "--restart unless-stopped"},
		{"unless-stopped", "--restart unless-stopped"},
		{"no", "--restart no"},
		{"on-failure:10", "--restart on-failure:10"},
		{"on-failure:1", "--restart on-failure:1"},
		{"on-failure:100", "--restart on-failure:100"},
	} {
		r := &testutil.FakeRunner{}
		if _, err := newDocker(r).Run(context.Background(), RunSpec{Image: "img", Name: "cp-d1", Network: "n", Restart: c.restart}); err != nil {
			t.Fatalf("%q: %v", c.restart, err)
		}
		run := r.Commands()[1]
		if !strings.Contains(run, " "+c.want+" ") || strings.Count(run, "--restart") != 1 {
			t.Errorf("%q: %s", c.restart, run)
		}
	}
	for _, bad := range []string{"always", "on-failure", "on-failure:0", "on-failure:-1", "on-failure:101", "on-failure:1x",
		"on-failure:01", "no ", "unless-stopped --privileged", "-d"} {
		r := &testutil.FakeRunner{}
		_, err := newDocker(r).Run(context.Background(), RunSpec{Image: "img", Name: "cp-d1", Network: "n", Restart: bad})
		if !errors.Is(err, ErrInvalidSpec) || len(r.Commands()) != 0 {
			t.Errorf("%q: err=%v cmds=%v", bad, err, r.Commands())
		}
	}
}

// probeNameRE is HTTPProbe's container name.
var probeNameRE = regexp.MustCompile(`^cp-probe-[0-9a-f]{16}$`)

func TestHTTPProbe(t *testing.T) {
	r := &testutil.FakeRunner{}
	if err := newDocker(r).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", 8080, "/health?x=1"); err != nil {
		t.Fatal(err)
	}
	calls := r.Calls()
	if len(calls) != 1 || len(calls[0].Args) < 5 || calls[0].Args[1] != "--rm" || calls[0].Args[2] != "--name" || !probeNameRE.MatchString(calls[0].Args[3]) {
		t.Fatalf("calls %v", r.Commands())
	}
	want := "docker run --rm --name " + calls[0].Args[3] + " --label cp.oneshot=probe --network cp-proj-p1 --memory 512m --cpus 0.5 --pids-limit 256 " +
		"--init --cap-drop ALL --security-opt no-new-privileges --read-only --user 65534:65534 busybox:1.36 " +
		"timeout -s KILL 8 wget -q -T 2 --spider http://cp-d1:8080/health?x=1"
	if got := calls[0].String(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	// The URL is one argv element: a path cannot add an authority or a flag.
	for _, p := range []string{"//evil.com/x", "/@evil.com", `/\evil`} {
		r := &testutil.FakeRunner{}
		if err := newDocker(r).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", 8080, p); err != nil {
			t.Fatalf("%q: %v", p, err)
		}
		args := r.Calls()[0].Args
		if last := args[len(args)-1]; last != "http://cp-d1:8080"+p {
			t.Errorf("%q: url %q", p, last)
		}
	}

	for _, c := range []struct {
		name     string
		err      error
		noAnswer bool
		status   int
	}{
		{"refused", NewExitError(1, "wget: can't connect to remote host (172.18.0.3): Connection refused", "docker run: exit status 1"), true, 0},
		{"no response", NewExitError(1, "wget: error getting response", "docker run: exit status 1"), true, 0},
		{"timeout", NewExitError(1, "wget: download timed out", "docker run: exit status 1"), true, 0},
		{"killed by timeout (drip)", NewExitError(137, "", "docker run: exit status 137"), true, 0},
		{"terminated", NewExitError(143, "", "docker run: exit status 143"), true, 0},
		{"404", NewExitError(1, "wget: server returned error: HTTP/1.1 404 Not Found", "docker run: exit status 1"), false, 404},
		{"503 http/1.0", NewExitError(1, "wget: server returned error: HTTP/1.0 503 Service Unavailable", "x"), false, 503},
		{"137 with a status line is still no answer", NewExitError(137, "wget: server returned error: HTTP/1.1 500 x", "x"), true, 0},
		{"docker 125", NewExitError(125, "Unable to find image", "docker run: exit status 125"), false, 0},
		{"other", errors.New("daemon down"), false, 0},
	} {
		r := &testutil.FakeRunner{Handle: func(testutil.Call) (string, error) { return "", c.err }}
		err := newDocker(r).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", 8080, "/health")
		if err == nil {
			t.Fatalf("%s: want an error", c.name)
		}
		if got := errors.Is(err, ErrNoAnswer); got != c.noAnswer {
			t.Errorf("%s: ErrNoAnswer=%v (err %v)", c.name, got, err)
		}
		var se *HTTPStatusError
		if got := errors.As(err, &se); got != (c.status != 0) || (got && se.Code != c.status) {
			t.Errorf("%s: status error %v (err %v)", c.name, se, err)
		}
		if se != nil && strings.Contains(err.Error(), "Not Found") {
			t.Errorf("%s: the reason phrase is the app's text, keep only the code: %v", c.name, err)
		}
		if len(r.Commands()) != 1 {
			t.Errorf("%s: no rm expected when docker returned: %v", c.name, r.Commands())
		}
	}

	// Its own deadline, like Probe; when it passes, the container is removed
	// with a live context (SEC-1: a killed client leaves it running).
	br := &blockingStreamRunner{blockRun: true}
	err := newDocker(br).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", 1, "/")
	br.mu.Lock()
	if err == nil || len(br.cmds) != 2 || !strings.HasPrefix(br.cmds[1], "docker rm -f cp-probe-") || br.rmCtx != nil || br.deadline > probeTimeout {
		t.Fatalf("err %v cmds %v rmCtx %v deadline %s", err, br.cmds, br.rmCtx, br.deadline)
	}
	br.mu.Unlock()
	for _, bad := range []string{"", "health", "/a b", "/a\nb", "/\x7f", "/é"} {
		r := &testutil.FakeRunner{}
		if err := newDocker(r).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", 8080, bad); err == nil || len(r.Commands()) != 0 {
			t.Errorf("path %q: err=%v cmds=%v", bad, err, r.Commands())
		}
	}
	for _, port := range []int{0, 65536} {
		r := &testutil.FakeRunner{}
		if err := newDocker(r).HTTPProbe(context.Background(), "cp-proj-p1", "cp-d1", port, "/"); err == nil || len(r.Commands()) != 0 {
			t.Errorf("port %d: err=%v", port, err)
		}
	}
}

// newOnceRunner scripts RunOnce's docker steps: create, start, logs
// (streamed), wait, rm. It records the env file's content at create.
func newOnceRunner(logs string, logsErr error, wait string, waitErr, createErr, startErr error, envContent *string) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		switch c.Args[0] {
		case "create":
			for i, a := range c.Args {
				if a == "--env-file" && envContent != nil {
					b, err := os.ReadFile(c.Args[i+1])
					if err != nil {
						return "", err
					}
					*envContent = string(b)
				}
			}
			return "abc\n", createErr
		case "start":
			return "", startErr
		case "logs":
			return logs, logsErr
		case "wait":
			return wait, waitErr
		}
		return "", nil
	}}
}

func TestRunOnceArgvEnvAndOutput(t *testing.T) {
	const secret = "s3cr3t-sentinel-value"
	var envContent string
	r := newOnceRunner("migrating\ndone\n", nil, "0\n", nil, nil, nil, &envContent)
	var out strings.Builder
	spec := RunSpec{
		Image: "reg/s1:abc", Name: "cp-pre-d1", Network: "cp-proj-p1",
		Labels:  map[string]string{"cp.serviceId": "s1", "cp.deploymentId": "d1"},
		Env:     map[string]string{"DATABASE_URL": secret, "PORT": "8080"},
		CapAdd:  []string{"CHOWN"},
		Restart: "on-failure:10", // ignored: a one-shot container never restarts
	}
	code, err := newDocker(r).RunOnce(context.Background(), spec, []string{"sh", "-c", "node migrate.js"}, time.Minute, &out)
	if err != nil || code != 0 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	calls := r.Calls()
	var envFile string
	for i, a := range calls[1].Args {
		if a == "--env-file" {
			envFile = calls[1].Args[i+1]
		}
	}
	want := []string{
		"docker rm -f -v cp-pre-d1",
		"docker create --name cp-pre-d1 --network cp-proj-p1 --memory 512m --cpus 0.5 --pids-limit 256 " +
			"--cap-drop ALL --cap-add CHOWN --security-opt no-new-privileges " +
			"--label com.docker.compose.project= --label com.docker.compose.service= " +
			"--label cp.deploymentId=d1 --label cp.oneshot=true --label cp.serviceId=s1 --label cp.stack= --env-file " + envFile + " --entrypoint sh reg/s1:abc -c node migrate.js",
		"docker start cp-pre-d1",
		"docker logs -f cp-pre-d1",
		"docker wait cp-pre-d1",
		"docker rm -f -v cp-pre-d1",
	}
	if got := r.Commands(); !slices.Equal(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !calls[3].Stream || calls[1].Stream || calls[2].Stream {
		t.Fatal("only docker logs is streamed")
	}
	for _, c := range calls {
		if strings.Contains(c.String(), secret) || slices.Contains(c.Args, "-d") || slices.Contains(c.Args, "--restart") || slices.Contains(c.Args, "--network-alias") {
			t.Fatalf("argv: %s", c)
		}
	}
	if !strings.Contains(envContent, "DATABASE_URL="+secret) {
		t.Fatalf("env file %q", envContent)
	}
	if _, err := os.Stat(envFile); !os.IsNotExist(err) {
		t.Fatal("env file must be deleted")
	}
	if out.String() != "migrating\ndone\n" {
		t.Fatalf("out %q", out.String())
	}
}

// STAFF-1/SEC-2: the exit code is the command's, 125 included, and no error
// carries the container's output (the logs step's stderr tail is the
// container's stderr). Docker's own failures (create, start, wait) return
// docker's text; it is never streamed to out.
func TestRunOnceExitCodes(t *testing.T) {
	const sentinel = "tenant-stderr-SENTINEL"
	tenantErr := NewExitError(1, sentinel, "docker logs: exit status 1: "+sentinel)
	for _, c := range []struct {
		name      string
		r         *testutil.FakeRunner
		code      int
		wantErr   string
		wantNoOut bool
	}{
		{"exit 3", newOnceRunner(sentinel+"\n", nil, "3\n", nil, nil, nil, nil), 3, "", false},
		{"exit 125 from the command", newOnceRunner(sentinel+"\n", tenantErr, "125\n", nil, nil, nil, nil), 125, "", false},
		{"exit 127", newOnceRunner("sh: x: not found\n", nil, "127", nil, nil, nil, nil), 127, "", false},
		{"exit 137", newOnceRunner("", nil, "137", nil, nil, nil, nil), 137, "", false},
		{"create fails", newOnceRunner("", nil, "", nil, NewExitError(125, "Error response from daemon: no such image", "docker create: exit status 125: Error response from daemon: no such image"), nil, nil),
			-1, "docker create", true},
		{"start fails", newOnceRunner("", nil, "", nil, nil, NewExitError(1, "Error response from daemon: network x not found", "docker start: exit status 1: Error response from daemon: network x not found"), nil),
			-1, "docker start", true},
		{"wait fails", newOnceRunner("", nil, "", errors.New("docker wait: daemon gone"), nil, nil, nil), -1, "docker wait", false},
		{"wait garbage", newOnceRunner("", nil, "x", nil, nil, nil, nil), -1, "unexpected exit code", false},
	} {
		var out strings.Builder
		code, err := newDocker(c.r).RunOnce(context.Background(), RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"},
			[]string{"sh", "-c", "x"}, time.Minute, &out)
		if code != c.code || (err != nil) != (c.wantErr != "") || (err != nil && !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: code=%d err=%v", c.name, code, err)
		}
		if err != nil && strings.Contains(err.Error(), sentinel) {
			t.Errorf("%s: the container's output reached the error: %v", c.name, err)
		}
		if c.wantNoOut && (out.Len() != 0 || strings.Contains(strings.Join(c.r.Commands(), " "), "logs")) {
			t.Errorf("%s: docker's failure must not stream anything: %q", c.name, out.String())
		}
		if cmds := c.r.Commands(); cmds[len(cmds)-1] != "docker rm -f -v cp-pre-d1" {
			t.Errorf("%s: the container must be removed at the end: %v", c.name, cmds)
		}
	}
}

// blockingStreamRunner's RunStream blocks until its context ends; with
// blockRun so does Run (except rm). It records every command, the context
// error of the last rm and the deadline of the first call.
type blockingStreamRunner struct {
	mu       sync.Mutex
	cmds     []string
	rmCtx    error
	blockRun bool
	deadline time.Duration
}

func (b *blockingStreamRunner) Run(ctx context.Context, _, name string, args ...string) (string, error) {
	b.mu.Lock()
	b.cmds = append(b.cmds, name+" "+strings.Join(args, " "))
	if dl, ok := ctx.Deadline(); ok && len(b.cmds) == 1 {
		b.deadline = time.Until(dl)
	}
	isRm := len(args) > 0 && args[0] == "rm"
	if isRm {
		b.rmCtx = ctx.Err()
	}
	b.mu.Unlock()
	if b.blockRun && !isRm {
		<-ctx.Done()
		return "", NewExitError(-1, "", "docker run: signal: killed")
	}
	if len(args) > 0 && args[0] == "wait" {
		return "0", nil
	}
	return "", nil
}

func (b *blockingStreamRunner) RunStream(ctx context.Context, _ string, _ map[string]string, _ io.Writer, name string, args ...string) error {
	b.mu.Lock()
	b.cmds = append(b.cmds, name+" "+strings.Join(args, " "))
	b.mu.Unlock()
	<-ctx.Done()
	return NewExitError(-1, "", "docker logs: signal: killed")
}

func TestRunOnceTimeoutRemovesTheContainer(t *testing.T) {
	r := &blockingStreamRunner{}
	code, err := newDocker(r).RunOnce(context.Background(), RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"},
		[]string{"sh", "-c", "sleep 999"}, 50*time.Millisecond, io.Discard)
	if !errors.Is(err, ErrRunOnceTimeout) || code != -1 {
		t.Fatalf("code=%d err=%v", code, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if last := r.cmds[len(r.cmds)-1]; last != "docker rm -f -v cp-pre-d1" || r.rmCtx != nil || slices.ContainsFunc(r.cmds, func(c string) bool { return strings.HasPrefix(c, "docker wait") }) {
		t.Fatalf("cmds %v rmCtx %v", r.cmds, r.rmCtx)
	}

	// A cancelled caller: the container is removed too, and the error is the
	// cancellation (not a timeout).
	r2 := &blockingStreamRunner{}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err = newDocker(r2).RunOnce(ctx, RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"}, []string{"sh"}, time.Minute, io.Discard)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrRunOnceTimeout) {
		t.Fatalf("err %v", err)
	}
	r2.mu.Lock()
	defer r2.mu.Unlock()
	if last := r2.cmds[len(r2.cmds)-1]; last != "docker rm -f -v cp-pre-d1" || r2.rmCtx != nil {
		t.Fatalf("cmds %v rmCtx %v", r2.cmds, r2.rmCtx)
	}
}

// R2-2: only this installation's pre-deploy containers (cp.oneshot=true and
// cp.stack=<Stack>) are swept; never probes, never without a Stack.
func TestSweepOneShots(t *testing.T) {
	ids := "0123456789ab\nabcdef012345\n"
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Args[0] == "ps" {
			return ids, nil
		}
		return "", nil
	}}
	d := newDocker(r)
	d.Stack = "st0123456789"
	n, err := d.SweepOneShots(context.Background())
	want := []string{"docker ps -a -q --filter label=cp.oneshot=true --filter label=cp.stack=st0123456789",
		"docker rm -f -v 0123456789ab", "docker rm -f -v abcdef012345"}
	if err != nil || n != 2 || !slices.Equal(r.Commands(), want) {
		t.Fatalf("n=%d err=%v cmds %v", n, err, r.Commands())
	}
	bad := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) { return "--privileged\n", nil }}
	bd := newDocker(bad)
	bd.Stack = "st0123456789"
	if _, err := bd.SweepOneShots(context.Background()); err == nil || len(bad.Commands()) != 1 {
		t.Fatalf("an unexpected id must stop the sweep: %v %v", err, bad.Commands())
	}
	for _, stack := range []string{"", "-x", "a b"} {
		none := &testutil.FakeRunner{}
		nd := newDocker(none)
		nd.Stack = stack
		if _, err := nd.SweepOneShots(context.Background()); err == nil || len(none.Commands()) != 0 {
			t.Fatalf("stack %q: err %v cmds %v", stack, err, none.Commands())
		}
	}
}

// R2-2: RunOnce labels its container with the stack.
func TestRunOnceStackLabel(t *testing.T) {
	r := newOnceRunner("", nil, "0", nil, nil, nil, nil)
	d := newDocker(r)
	d.Stack = "st0123456789"
	if _, err := d.RunOnce(context.Background(), RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"}, []string{"sh"}, time.Minute, io.Discard); err != nil {
		t.Fatal(err)
	}
	if create := r.Commands()[1]; !strings.Contains(create, "--label cp.oneshot=true --label cp.stack=st0123456789 ") {
		t.Fatalf("create %s", create)
	}
}

// R2-1: a start the daemon refuses because the entrypoint is missing or not
// executable reads the container's exit code: 127/126 are the command's.
func TestRunOnceStartFailureExitCode(t *testing.T) {
	startErr := NewExitError(1, `Error response from daemon: exec: "sh": executable file not found in $PATH`, "docker start: exit status 1")
	for _, c := range []struct {
		inspect    string
		inspectErr error
		code       int
		wantErr    bool
	}{
		{"127\n", nil, 127, false},
		{"126", nil, 126, false},
		{"128", nil, -1, true},
		{"0", nil, -1, true},
		{"", errors.New("no such object"), -1, true},
	} {
		r := &testutil.FakeRunner{Handle: func(call testutil.Call) (string, error) {
			switch call.Args[0] {
			case "start":
				return "", startErr
			case "inspect":
				return c.inspect, c.inspectErr
			}
			return "", nil
		}}
		var out strings.Builder
		code, err := newDocker(r).RunOnce(context.Background(), RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"}, []string{"sh", "-c", "x"}, time.Minute, &out)
		if code != c.code || (err != nil) != c.wantErr || out.Len() != 0 {
			t.Errorf("inspect %q/%v: code=%d err=%v out=%q", c.inspect, c.inspectErr, code, err, out.String())
		}
		if !slices.Contains(r.Commands(), "docker inspect -f {{.State.ExitCode}} cp-pre-d1") || r.Commands()[len(r.Commands())-1] != "docker rm -f -v cp-pre-d1" {
			t.Errorf("cmds %v", r.Commands())
		}
	}
}

func TestSweepEnvFiles(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-2 * time.Hour)
	mk := func(name string, mod time.Time) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("K=V\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := mk("cp-env-111", old)
	fresh := mk("cp-env-222", time.Now())
	other := mk("other-333", old)
	target := mk("target", old)
	if err := os.Symlink(target, filepath.Join(dir, "cp-env-link")); err != nil {
		t.Fatal(err)
	}
	n, err := SweepEnvFiles(dir, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for p, gone := range map[string]bool{stale: true, fresh: false, other: false, target: false, filepath.Join(dir, "cp-env-link"): false} {
		if _, err := os.Lstat(p); os.IsNotExist(err) != gone {
			t.Errorf("%s: gone=%v", p, os.IsNotExist(err))
		}
	}
}

func TestRunOnceRefusesBadInput(t *testing.T) {
	ok := RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n"}
	for name, c := range map[string]struct {
		spec RunSpec
		cmd  []string
	}{
		"empty cmd":    {ok, nil},
		"flag entry":   {ok, []string{"--privileged"}},
		"empty entry":  {ok, []string{""}},
		"bad name":     {RunSpec{Image: "img", Name: "-x", Network: "n"}, []string{"sh"}},
		"alias":        {RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n", Aliases: []string{"svc-s1"}}, []string{"sh"}},
		"publish":      {RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n", ContainerPort: 1, PublishPort: 2}, []string{"sh"}},
		"volume":       {RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n", Volume: "v", VolumeTarget: "/d"}, []string{"sh"}},
		"bad env":      {RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n", Env: map[string]string{"A": "x\ny"}}, []string{"sh"}},
		"bad restart":  {RunSpec{Image: "img", Name: "cp-pre-d1", Network: "n", Restart: "always"}, []string{"sh"}},
		"bad image":    {RunSpec{Image: "-v", Name: "cp-pre-d1", Network: "n"}, []string{"sh"}},
		"zero timeout": {ok, []string{"sh"}},
	} {
		r := &testutil.FakeRunner{}
		timeout := time.Minute
		if name == "zero timeout" {
			timeout = 0
		}
		if _, err := newDocker(r).RunOnce(context.Background(), c.spec, c.cmd, timeout, io.Discard); err == nil || len(r.Commands()) != 0 {
			t.Errorf("%s: err=%v cmds=%v", name, err, r.Commands())
		}
	}
	// A runner that cannot stream.
	if _, err := newDocker(plainRunner{}).RunOnce(context.Background(), ok, []string{"sh"}, time.Minute, io.Discard); err == nil {
		t.Fatal("a runner without RunStream must be refused")
	}
}

type plainRunner struct{}

func (plainRunner) Run(context.Context, string, string, ...string) (string, error) { return "", nil }
