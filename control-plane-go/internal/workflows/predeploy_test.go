package workflows

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

func intp(v int) *int { return &v }

func appErr(typ string) error { return temporal.NewNonRetryableApplicationError("x", typ, nil) }

// Plan 4 Task 10: the restart policy mapping.
func TestRestartPolicy(t *testing.T) {
	for _, c := range []struct {
		policy  string
		retries *int
		want    string
	}{
		{"", nil, "on-failure:10"},
		{"on_failure", nil, "on-failure:10"},
		{"on_failure", intp(3), "on-failure:3"},
		{"on_failure", intp(100), "on-failure:100"},
		{"on_failure", intp(500), "on-failure:100"},
		{"on_failure", intp(0), "no"}, // docker reads on-failure:0 as "no limit"
		{"always", intp(3), "unless-stopped"},
		{"never", nil, "no"},
	} {
		if got := restartPolicy(store.ServiceSettings{RestartPolicy: c.policy, RestartMaxRetries: c.retries}); got != c.want {
			t.Errorf("%q/%v: %s, want %s", c.policy, c.retries, got, c.want)
		}
	}
}

// The restart policy reaches the app container's spec; managed databases
// always restart.
func TestRunContainerRestartPolicy(t *testing.T) {
	for _, c := range []struct {
		typ      string
		settings store.ServiceSettings
		want     string
	}{
		{store.TypeApp, store.ServiceSettings{RestartPolicy: "on_failure"}, "on-failure:10"},
		{store.TypeApp, store.ServiceSettings{RestartPolicy: "never"}, "no"},
		{store.TypeApp, store.ServiceSettings{RestartPolicy: "always"}, "unless-stopped"},
		{store.TypeNodejs, store.ServiceSettings{RestartPolicy: "on_failure", RestartMaxRetries: intp(4)}, "on-failure:4"},
		{store.TypeRedis, store.ServiceSettings{RestartPolicy: "never"}, "unless-stopped"},
	} {
		e := newEnv(t)
		j := e.job(t, c.typ)
		image := "reg:5001/" + j.ServiceID + ":main"
		j.Image = &image
		j.Settings = c.settings
		if c.typ == store.TypeRedis {
			mustT(t, e.acts.EnsureCredentials(context.Background(), j))
		}
		if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n", Volume: "cp-vol-" + j.ServiceID}); err != nil {
			t.Fatalf("%s: %v", c.typ, err)
		}
		if got := e.docker.specs[0].Restart; got != c.want {
			t.Errorf("%s %+v: restart %q, want %q", c.typ, c.settings, got, c.want)
		}
	}
}

// preDeployJob is an app job with a built image, a pre-deploy command and a
// secret variable.
func preDeployJob(t *testing.T, e env, secret string) store.Job {
	t.Helper()
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	j.Settings.PreDeployCommand = strp("node migrate.js --url \"$DATABASE_URL\"")
	enc, err := e.acts.Secrets.Encrypt(secret)
	mustT(t, err)
	mustT(t, upsertErr(e.st.UpsertEnvVar(context.Background(), j.ServiceID, "DATABASE_URL", enc)))
	return j
}

func entriesOf(w *buildLogWriter, source string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.entries {
		if e.Source == source {
			out = append(out, e.Message)
		}
	}
	return out
}

func TestPreDeploySuccess(t *testing.T) {
	const secret = "postgres://u:sentinel-secret-1@db/x"
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	j := preDeployJob(t, e, secret)
	j.Providers = []string{"node"}
	e.docker.onceOut = "using " + secret + "\nmigrated 2 tables\n"
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "cp-proj-" + j.ProjectID}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.docker.calls, []string{"pull " + *j.Image, "once cp-pre-" + j.DeploymentID}) {
		t.Fatalf("calls %v", e.docker.calls)
	}
	s := e.docker.onceSpecs[0]
	if s.Image != *j.Image || s.Network != "cp-proj-"+j.ProjectID || len(s.Aliases) != 0 || s.Labels["cp.serviceId"] != j.ServiceID ||
		!slices.Equal(s.CapAdd, TenantCaps) || s.Env["PORT"] != "8080" || s.Env["NODE_ENV"] != "production" || s.Env["DATABASE_URL"] != secret {
		t.Fatalf("spec %+v", s)
	}
	if cmd := e.docker.onceCmds[0]; !slices.Equal(cmd, []string{"sh", "-c", *j.Settings.PreDeployCommand}) {
		t.Fatalf("cmd %q", cmd)
	}
	got := entriesOf(w, "predeploy")
	want := []string{msgPreDeployStart, "using [redacted]", "migrated 2 tables", msgPreDeployDone}
	if !slices.Equal(got, want) {
		t.Fatalf("log %q\nwant %q", got, want)
	}
	if strings.Contains(e.logBuf.String(), "migrate.js") || strings.Contains(e.logBuf.String(), secret) {
		t.Fatalf("the worker log holds the command or a value: %s", e.logBuf.String())
	}
}

func TestPreDeployFailures(t *testing.T) {
	const secret = "sentinel-secret-2"
	for _, c := range []struct {
		name      string
		code      int
		err       error
		port      string // PORT variable
		pullFail  int
		wantType  string // non-retryable type, "" for retryable
		wantMsg   string
		source    string   // where the [error] line goes (default predeploy)
		wantLines []string // the last lines of that source; "" = checked by prefix below
		wantCalls int      // RunOnce calls
	}{
		{name: "exit 3", code: 3, wantType: "PreDeployFailed", wantMsg: "predeploy_failed: exit 3",
			wantLines: []string{"[error] The pre-deploy command exited with code 3." + notStartedSuffix}, wantCalls: 1},
		// STAFF-1/SEC-2: 125 is the command's own code, not docker's.
		{name: "exit 125", code: 125, wantType: "PreDeployFailed", wantMsg: "predeploy_failed: exit 125",
			wantLines: []string{"[error] The pre-deploy command exited with code 125." + notStartedSuffix}, wantCalls: 1},
		{name: "exit 127", code: 127, wantType: "PreDeployFailed", wantMsg: "predeploy_failed: exit 127",
			wantLines: []string{"[error] The pre-deploy command exited with code 127." + notStartedSuffix, exitHint(127)}, wantCalls: 1},
		{name: "exit 126", code: 126, wantType: "PreDeployFailed", wantMsg: "predeploy_failed: exit 126",
			wantLines: []string{"[error] The pre-deploy command exited with code 126." + notStartedSuffix, exitHint(126)}, wantCalls: 1},
		{name: "exit 137", code: 137, wantType: "PreDeployFailed", wantMsg: "predeploy_failed: exit 137",
			wantLines: []string{"[error] The pre-deploy command exited with code 137." + notStartedSuffix, hintExit137}, wantCalls: 1},
		{name: "timeout", err: fmt.Errorf("%w after x", runtime.ErrRunOnceTimeout), code: -1, wantType: "PreDeployFailed",
			wantMsg: "predeploy_failed: timed out after ", wantLines: []string{""}, wantCalls: 1},
		{name: "docker failed", err: errors.New("docker create: exit status 125: daemon"), code: -1,
			wantMsg: "docker create: exit status 125", wantLines: []string{"[error] " + msgPreDeployServer}, wantCalls: 1},
		{name: "pull keeps failing", pullFail: -1, wantMsg: "registry unavailable", wantLines: []string{"[error] " + msgPreDeployServer}},
		// STAFF-4: a variables/settings sentence goes to system from PreDeploy too.
		{name: "bad PORT", port: "abc", wantType: "InvalidPortVariable", wantMsg: "invalid_port_variable", source: "system",
			wantLines: []string{"[error] " + msgInvalidPortVar}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.acts.Cfg.PreDeployPullBackoff = time.Millisecond
			w := &buildLogWriter{}
			e.acts.BuildLogs = w
			j := preDeployJob(t, e, secret)
			if c.port != "" {
				enc, err := e.acts.Secrets.Encrypt(c.port)
				mustT(t, err)
				mustT(t, upsertErr(e.st.UpsertEnvVar(context.Background(), j.ServiceID, "PORT", enc)))
			}
			e.docker.onceCode, e.docker.onceErr, e.docker.pullFail = c.code, c.err, c.pullFail
			_, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"})
			if err == nil || !strings.Contains(err.Error(), c.wantMsg) {
				t.Fatalf("err %v, want %q", err, c.wantMsg)
			}
			if c.wantType != "" && !isNonRetryableType(err, c.wantType) {
				t.Fatalf("err %v, want non-retryable %s", err, c.wantType)
			}
			if c.wantType == "" && isNonRetryable(err) {
				t.Fatalf("err %v must stay retryable", err)
			}
			if strings.Contains(err.Error(), "migrate.js") || strings.Contains(err.Error(), secret) {
				t.Fatalf("the error holds the command or a value: %v", err)
			}
			if len(e.docker.onceCmds) != c.wantCalls {
				t.Fatalf("RunOnce called %d times", len(e.docker.onceCmds))
			}
			src := c.source
			if src == "" {
				src = "predeploy"
			}
			got := entriesOf(w, src)
			if len(got) < len(c.wantLines) {
				t.Fatalf("log %q, want last %q", got, c.wantLines)
			}
			tail := got[len(got)-len(c.wantLines):]
			for i, want := range c.wantLines {
				if want == "" { // timeout: the cap depends on the test env's deadline
					d := humanDuration(e.docker.onceTimeouts[0])
					want = "[error] The pre-deploy command ran longer than " + d + " and was stopped." + notStartedSuffix
					if !strings.HasSuffix(err.Error(), "timed out after "+d+" (type: PreDeployFailed, retryable: false)") {
						t.Fatalf("err %v names another duration than %s", err, d)
					}
				}
				if tail[i] != want {
					t.Fatalf("log %q\nwant last %q", got, c.wantLines)
				}
			}
			for _, src := range []string{"predeploy", "system"} {
				for _, m := range entriesOf(w, src) {
					if strings.Contains(m, "migrate.js") || strings.Contains(m, secret) {
						t.Fatalf("log line holds the command or a value: %q", m)
					}
				}
			}
		})
	}
}

// STAFF-6: a failed pull is retried inside the activity before the command
// runs (the activity has one attempt).
func TestPreDeployRetriesThePull(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.PreDeployPullBackoff = time.Millisecond
	j := preDeployJob(t, e, "sentinel-secret-3")
	e.docker.pullFail = 2
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	pulls := 0
	for _, c := range e.docker.calls {
		if strings.HasPrefix(c, "pull ") {
			pulls++
		}
	}
	if pulls != 3 || len(e.docker.onceCmds) != 1 {
		t.Fatalf("pulls %d runs %d", pulls, len(e.docker.onceCmds))
	}
}

// STAFF-3: the command's cap keeps a margin to the activity deadline.
func TestCommandTimeout(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		deadline time.Duration
		has      bool
		want     time.Duration
	}{
		{0, false, 10 * time.Minute},
		{15 * time.Minute, true, 10 * time.Minute},
		{6 * time.Minute, true, 5*time.Minute + 30*time.Second},
		{40 * time.Second, true, 10 * time.Second}, // below minPreDeployRun: refused by preDeploy
	} {
		if got := commandTimeout(10*time.Minute, now.Add(c.deadline), c.has, now); got != c.want {
			t.Errorf("%s/%v: %s, want %s", c.deadline, c.has, got, c.want)
		}
	}
	// In the activity test env the passed cap is below the deadline.
	e := newEnv(t)
	j := preDeployJob(t, e, "sentinel-secret-4")
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil {
		t.Fatal(err)
	}
	if got := e.docker.onceTimeouts[0]; got <= 0 || got > 10*time.Minute {
		t.Fatalf("cap %s", got)
	}
}

// Product D5.1: durations in tenant text.
func TestHumanDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		15 * time.Second: "15s", 60 * time.Second: "60s", 119 * time.Second: "119s", 150 * time.Second: "150s",
		2 * time.Minute: "2 minutes", 600 * time.Second: "10 minutes", 5 * time.Minute: "5 minutes",
		50 * time.Millisecond: "50ms",
	} {
		if got := humanDuration(d); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
}

func TestPreDeployNothingToDo(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: j, Network: "n"}); err != nil || len(e.docker.calls) != 0 {
		t.Fatalf("no command: err %v calls %v", err, e.docker.calls)
	}
	r := e.job(t, store.TypeRedis)
	r.Settings.PreDeployCommand = strp("true")
	if _, err := e.run(t, e.acts.PreDeploy, PreDeployInput{Job: r, Network: "n"}); err != nil || len(e.docker.calls) != 0 {
		t.Fatalf("managed: err %v calls %v", err, e.docker.calls)
	}
}

func TestPreDeployTimeoutSetting(t *testing.T) {
	a := &Activities{}
	if a.preDeployTimeout() != 10*time.Minute {
		t.Fatal("default")
	}
	a.Cfg.PreDeployTimeout = time.Minute
	if a.preDeployTimeout() != time.Minute {
		t.Fatal("lowered")
	}
	a.Cfg.PreDeployTimeout = time.Hour
	if a.preDeployTimeout() != 10*time.Minute {
		t.Fatal("never above 10 min")
	}
}

// A non-retryable RunContainer failure from the service's own variables or
// settings writes one fixed [error] line (Task 8 STAFF-1 (b)), never the value.
func TestRunContainerFailureLine(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	enc, err := e.acts.Secrets.Encrypt("not-a-port-sentinel")
	mustT(t, err)
	mustT(t, upsertErr(e.st.UpsertEnvVar(context.Background(), j.ServiceID, "PORT", enc)))
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "n"}); !isNonRetryableType(err, "InvalidPortVariable") {
		t.Fatalf("err %v", err)
	}
	if got := entriesOf(w, "system"); !slices.Equal(got, []string{"[error] " + msgInvalidPortVar}) {
		t.Fatalf("log %q", got)
	}

	// A retryable failure (docker run) writes nothing.
	e2 := newEnv(t)
	w2 := &buildLogWriter{}
	e2.acts.BuildLogs = w2
	j2 := e2.job(t, store.TypeApp)
	j2.Image = &image
	e2.docker.runErr = errors.New("docker run: daemon busy")
	if _, err := e2.run(t, e2.acts.RunContainer, RunInput{Job: j2, Network: "n"}); err == nil || isNonRetryable(err) {
		t.Fatalf("err %v", err)
	}
	if len(w2.messages()) != 0 {
		t.Fatalf("log %q", w2.messages())
	}
	for _, typ := range []string{"InvalidPortVariable", "InvalidTargetPort", "InvalidSpec"} {
		if deployFailureLine(appErr(typ)) == "" {
			t.Errorf("%s: no line", typ)
		}
	}
	if deployFailureLine(appErr("PasswordMissing")) != "" || deployFailureLine(errors.New("x")) != "" {
		t.Error("only settings and variable failures get a line")
	}
}

// HTTP health check (healthcheckPath): every probe is an HTTP GET; a 2xx
// passes; another status fails with its own sentence and [error] line.
func TestWaitHealthyHTTPPath(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	e.docker.httpStatus = map[int]int{8080: 200}
	val, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Path: "/health", DeploymentID: "d1"})
	if err != nil {
		t.Fatal(err)
	}
	var res WaitResult
	mustT(t, val.Get(&res))
	if res.Port != 8080 || !slices.Contains(e.docker.calls, "http cp-d1:8080/health") || slices.ContainsFunc(e.docker.calls, func(c string) bool {
		return strings.HasPrefix(c, "probe")
	}) {
		t.Fatalf("res %+v calls %v", res, e.docker.calls)
	}

	e.docker.httpStatus = map[int]int{8080: 503}
	e.docker.calls = nil
	_, err = e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Path: "/health", DeploymentID: "d1", Discover: true})
	want := "health check failed: /health on port 8080 did not answer with a 2xx status within 50ms (last answer: HTTP 503). " +
		"Make the app answer 2xx there, or change Healthcheck path in Settings."
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "listening") {
		t.Fatalf("err %v\nwant %s", err, want)
	}
	// Product D5.2: the tenant line starts with a capital, like every other [error] sentence.
	if got := entriesOf(w, "system"); !slices.Equal(got, []string{"[error] H" + want[1:] + tagHealthFailed}) {
		t.Fatalf("log %q", got)
	}
}

// Without a path the TCP probe is used, as before.
func TestWaitHealthyTCPWithoutPath(t *testing.T) {
	e := newEnv(t)
	if _, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(e.docker.calls, func(c string) bool { return strings.HasPrefix(c, "http") }) {
		t.Fatalf("calls %v", e.docker.calls)
	}
}

// healthcheckTimeout: a service timeout replaces HEALTH_TIMEOUT_SECONDS and
// is capped at 600 s, like the global one.
func TestHealthTimeout(t *testing.T) {
	a := &Activities{Cfg: ActivityConfig{HealthTimeout: time.Minute}}
	for _, c := range []struct{ in, want time.Duration }{
		{0, time.Minute},
		{30 * time.Second, 30 * time.Second},
		{900 * time.Second, 600 * time.Second},
	} {
		if got := a.healthTimeout(WaitInput{Timeout: c.in}); got != c.want {
			t.Errorf("%s: %s, want %s", c.in, got, c.want)
		}
	}
	a.Cfg.HealthTimeout = 20 * time.Minute
	if a.healthTimeout(WaitInput{}) != 600*time.Second {
		t.Error("the global timeout is capped too")
	}
	// The service timeout is the one waited for (and named in the error).
	e := newEnv(t)
	e.docker.probeFail = -1
	e.acts.Cfg.HealthTimeout = time.Hour
	start := time.Now()
	_, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Timeout: 30 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "within 30ms") || time.Since(start) > 10*time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}
}

// The [error] line of a failed health check: the error's own text with the
// tag; the docker-error variant gets the fixed sentence (never docker's
// text); no line without a deployment ID (a pre-Task 9 history's input).
func TestWaitHealthyFailureLine(t *testing.T) {
	e := newEnv(t)
	w := &buildLogWriter{}
	e.acts.BuildLogs = w
	e.docker.open = map[int]bool{}
	_, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, DeploymentID: "d1"})
	if err == nil {
		t.Fatal("want a failure")
	}
	if got := entriesOf(w, "system"); !slices.Equal(got, []string{"[error] H" + err.Error()[strings.Index(err.Error(), "health check failed")+1:] + tagHealthFailed}) {
		t.Fatalf("log %q (err %v)", got, err)
	}

	e2 := newEnv(t)
	w2 := &buildLogWriter{}
	e2.acts.BuildLogs = w2
	e2.docker.probeFail = -1 // "connection refused": the probe itself failed
	_, err = e2.run(t, e2.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, DeploymentID: "d1"})
	if err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("err %v", err)
	}
	if got := entriesOf(w2, "system"); !slices.Equal(got, []string{"[error] " + msgHealthProbeBroken + tagHealthFailed}) {
		t.Fatalf("log %q", got)
	}

	e3 := newEnv(t)
	w3 := &buildLogWriter{}
	e3.acts.BuildLogs = w3
	e3.docker.open = map[int]bool{}
	if _, err := e3.run(t, e3.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080}); err == nil || len(w3.messages()) != 0 {
		t.Fatalf("err %v log %q", err, w3.messages())
	}
}

// Verifier VER-1: with a health check path, discovery checks a candidate
// with the HTTP probe too. A port that accepts TCP but answers 500 on the
// path is not routed to.
func TestWaitHealthyDiscoveryUsesTheHTTPProbe(t *testing.T) {
	e := newEnv(t)
	e.acts.Cfg.DiscoverAfter = time.Millisecond
	e.acts.Cfg.HealthTimeout = 200 * time.Millisecond
	e.docker.open = map[int]bool{3000: true}     // TCP would pass
	e.docker.httpStatus = map[int]int{3000: 500} // HTTP does not
	e.docker.listening = []int{3000}
	_, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, Path: "/health", Discover: true})
	if err == nil {
		t.Fatal("a candidate that fails the HTTP probe must not be routed to")
	}
	if !slices.Contains(e.docker.calls, "http cp-d1:3000/health") {
		t.Fatalf("the candidate was not probed over HTTP: %v", e.docker.calls)
	}
}

// A failed health check puts the container's own output and its exit code in
// the deployment's log, before the [error] line.
func TestWaitHealthyFailureShowsTheContainersOutput(t *testing.T) {
	const name = "d1/cp-d1"
	for _, c := range []struct {
		name   string
		state  runtime.ContainerState
		silent bool
		tail   error
		want   []string
	}{
		{"crashed", runtime.ContainerState{Exists: true, ExitCode: 2}, false, nil, []string{"[info] The container exited with code 2."}},
		{"crash loop", runtime.ContainerState{Exists: true, Running: true, Restarting: true, ExitCode: 137}, false, nil,
			[]string{"[info] The container exited with code 137.", hintAppExit137}},
		{"running, silent", runtime.ContainerState{Exists: true, Running: true}, true, nil, []string{msgNoOutput}},
		{"docker logs failed", runtime.ContainerState{Exists: true, Running: true}, false, errors.New("boom"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			w := &buildLogWriter{}
			e.acts.BuildLogs = w
			e.docker.open = map[int]bool{}
			e.docker.states = []runtime.ContainerState{c.state}
			e.logs.silent, e.logs.tailErr = c.silent, c.tail
			if _, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, DeploymentID: "d1"}); err == nil {
				t.Fatal("want a failure")
			}
			got := entriesOf(w, "system")
			if !slices.Equal(e.logs.tailed, []string{name}) || len(got) != len(c.want)+1 || !slices.Equal(got[:len(c.want)], c.want) ||
				!strings.HasSuffix(got[len(got)-1], tagHealthFailed) {
				t.Fatalf("tailed %v log %q", e.logs.tailed, got)
			}
		})
	}

	gone := newEnv(t) // docker's own "No such container" is not the app's output
	gone.docker.open = map[int]bool{}
	gone.docker.states = []runtime.ContainerState{{}}
	if _, err := gone.run(t, gone.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, DeploymentID: "d1"}); err == nil || len(gone.logs.tailed) != 0 {
		t.Fatalf("err %v tailed %v", err, gone.logs.tailed)
	}

	e := newEnv(t) // a healthy app is left to the log stream
	if _, err := e.run(t, e.acts.WaitHealthy, WaitInput{Network: "n", Host: "cp-d1", Port: 8080, DeploymentID: "d1"}); err != nil || len(e.logs.tailed) != 0 {
		t.Fatalf("err %v tailed %v", err, e.logs.tailed)
	}
}
