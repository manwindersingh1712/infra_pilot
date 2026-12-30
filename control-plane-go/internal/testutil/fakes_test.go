package testutil

import (
	"context"
	"strings"
	"testing"

	"infrapilot/internal/runtime"
)

var _ runtime.EnvRunner = (*FakeRunner)(nil)

// Plan 4 Task 6: FakeRunner records RunEnv's env per call, and Commands()
// never prints a value.
func TestFakeRunnerRecordsEnvButNeverPrintsIt(t *testing.T) {
	var seen Call
	r := &FakeRunner{Handle: func(c Call) (string, error) { seen = c; return "ok", nil }}
	env := map[string]string{"CP_BUILD_SECRET_0": "s3ntinel-VALUE-9f"}
	out, err := r.RunEnv(context.Background(), "/d", env, "docker", "buildx", "build")
	if err != nil || out != "ok" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	env["CP_BUILD_SECRET_0"] = "changed" // the record is a copy
	if _, err := r.Run(context.Background(), "", "docker", "push", "img"); err != nil {
		t.Fatal(err)
	}
	if seen.Env != nil {
		t.Fatalf("Run recorded env %v", seen.Env)
	}
	calls := r.Calls()
	if len(calls) != 2 || calls[0].Env["CP_BUILD_SECRET_0"] != "s3ntinel-VALUE-9f" || calls[0].Dir != "/d" || calls[1].Env != nil {
		t.Fatalf("calls %+v", calls)
	}
	if _, err := r.RunEnv(context.Background(), "", nil, "railpack", "prepare"); err != nil {
		t.Fatal(err)
	}
	if e := r.Calls()[2].Env; e == nil || len(e) != 0 {
		t.Fatalf("RunEnv with nil env recorded %v", e)
	}
	cmds := strings.Join(r.Commands(), "\n")
	if strings.Contains(cmds, "s3ntinel") || strings.Contains(cmds, "CP_BUILD_SECRET") {
		t.Fatalf("Commands() printed env: %s", cmds)
	}
	if cmds != "docker buildx build\ndocker push img\nrailpack prepare" {
		t.Fatalf("Commands() = %q", cmds)
	}
}
