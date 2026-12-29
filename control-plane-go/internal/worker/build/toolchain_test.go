package build

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"infrapilot/internal/testutil"
)

func railpackRunner(out string, err error) *testutil.FakeRunner {
	return &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) { return out, err }}
}

func TestCheckRailpackAcceptsThePinnedVersion(t *testing.T) {
	r := railpackRunner("railpack version 0.46.2\n", nil)
	if err := CheckRailpack(context.Background(), r, "/opt/bin/railpack", "0.46.2"); err != nil {
		t.Fatal(err)
	}
	if got := r.Commands(); len(got) != 1 || got[0] != "/opt/bin/railpack --version" {
		t.Fatalf("commands = %v", got)
	}
	// A "v" prefix is a format, not another version.
	for _, out := range []string{"railpack v0.46.2", "0.46.2", "v0.46.2\n"} {
		if err := CheckRailpack(context.Background(), railpackRunner(out, nil), "railpack", "0.46.2"); err != nil {
			t.Errorf("%q: %v", out, err)
		}
	}
}

func TestCheckRailpackRefusesAnotherVersion(t *testing.T) {
	// 0.46.20 contains "0.46.2" as a substring; it must still be refused.
	for _, out := range []string{"railpack version 0.39.0", "railpack version 0.46.20", "railpack version 10.46.2",
		"railpack version 0.46.2-rc.1", "railpack version 0.46.2+build.5", "railpack version v0.46.2-rc.1", "something else"} {
		err := CheckRailpack(context.Background(), railpackRunner(out, nil), "railpack", "0.46.2")
		if err == nil {
			t.Errorf("%q: expected an error", out)
			continue
		}
		for _, want := range []string{"0.46.2 required", "scripts/install-railpack.sh 0.46.2"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: error %q does not contain %q", out, err, want)
			}
		}
	}
	for out, want := range map[string]string{
		"railpack version 0.39.0":      `railpack "0.39.0" found, 0.46.2 required`,
		"railpack v0.47.0":             `railpack "0.47.0" found, 0.46.2 required`,
		"railpack version 0.46.2-rc.1": `railpack "0.46.2-rc.1" found, 0.46.2 required`,
	} {
		err := CheckRailpack(context.Background(), railpackRunner(out, nil), "railpack", "0.46.2")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", out, err, want)
		}
	}
}

func TestCheckRailpackMissingBinaryNamesTheSetting(t *testing.T) {
	notFound := fmt.Errorf("railpack --version: %w", &exec.Error{Name: "railpack", Err: exec.ErrNotFound})
	err := CheckRailpack(context.Background(), railpackRunner("", notFound), "railpack", "0.46.2")
	if err == nil || !strings.Contains(err.Error(), "RAILPACK_BIN") || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err = %v, want RAILPACK_BIN named and exec.ErrNotFound wrapped", err)
	}
}
