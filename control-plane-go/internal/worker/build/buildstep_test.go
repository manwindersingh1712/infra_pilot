package build

import (
	"context"
	"errors"
	"strings"
	"testing"

	"infrapilot/internal/runtime"
	"infrapilot/internal/store"
)

const stepFail = `#7 [stage-0 2/2] RUN exit 3
#7 ERROR: process "/bin/sh -c exit 3" did not complete successfully: exit code: 3
------
ERROR: failed to build: failed to solve: process "/bin/sh -c exit 3" did not complete successfully: exit code: 3`

// Task 7 ruling 1: only BuildKit's final error line counts.
func TestBuildStepExitCode(t *testing.T) {
	for name, tc := range map[string]struct {
		stderr string
		code   int
		ok     bool
	}{
		"step exit 3": {stepFail, 3, true},
		"oom 137":     {`ERROR: failed to build: failed to solve: process "/bin/sh -c npm ci" did not complete successfully: exit code: 137`, 137, true},
		"pull":        {`ERROR: failed to build: failed to solve: busybox:9.9: failed to resolve source metadata for docker.io/library/busybox:9.9: not found`, 0, false},
		"rpc":         {`ERROR: failed to build: failed to solve: rpc error: code = Unavailable desc = connection reset`, 0, false},
		"last line is a pull failure": {"#7 ERROR: process \"x\" did not complete successfully: exit code: 1\n" +
			`ERROR: failed to solve: process "x" did not complete successfully: exit code: 1` + "\n" +
			`ERROR: failed to build: failed to solve: failed to do request: Head "https://registry-1.docker.io/v2/": dial tcp: i/o timeout`, 0, false},
		"no solve line": {`#7 ERROR: process "x" did not complete successfully: exit code: 1`, 0, false},
		"empty":         {"", 0, false},
	} {
		code, ok := buildStepExitCode(tc.stderr)
		if code != tc.code || ok != tc.ok {
			t.Errorf("%s: (%d, %v), want (%d, %v)", name, code, ok, tc.code, tc.ok)
		}
	}
}

// A failed RUN step is a *BuildStepFailedError with fixed text (no stderr,
// no exit code in Error()); a pull failure and a push failure stay plain
// (retryable) errors.
func TestBuildAndPushBuildStepFailed(t *testing.T) {
	r := newDetectRunner(t, "express", "express", nil)
	r.buildErr = runtime.NewExitError(1, stepFail+" s3ntinel-VALUE-9f", "docker buildx: exit status 1: "+stepFail)
	_, err := newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	var bs *BuildStepFailedError
	if !errors.As(err, &bs) || bs.Code != 3 {
		t.Fatalf("err = %v", err)
	}
	if err.Error() != "build_failed: a build step exited with an error" {
		t.Fatalf("message %q", err.Error())
	}

	pull := `ERROR: failed to build: failed to solve: failed to resolve source metadata for docker.io/x: not found`
	r = newDetectRunner(t, "express", "express", nil)
	r.buildErr = runtime.NewExitError(1, pull, "docker buildx: exit status 1: "+pull)
	_, err = newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	if err == nil || errors.As(err, &bs) {
		t.Fatalf("pull: err = %v", err)
	}

	r = newDetectRunner(t, "express", "express", nil)
	r.pushErr = runtime.NewExitError(1, stepFail, "docker push: exit status 1: "+stepFail)
	_, err = newRailpackBuilder(r.FakeRunner).BuildAndPush(context.Background(), appSpec(t, store.TypeApp))
	if err == nil || errors.As(err, &bs) || !strings.HasPrefix(err.Error(), "docker push") {
		t.Fatalf("push: err = %v", err)
	}
}
