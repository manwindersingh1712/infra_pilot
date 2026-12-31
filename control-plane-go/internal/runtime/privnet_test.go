package runtime

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"infrapilot/internal/testutil"
)

// Plan 4 P2-3: aliases are DNS names (labels of letters, digits and inner
// hyphens, 1-63 characters each); a slug may start with a digit.
func TestRunSpecAliasValidation(t *testing.T) {
	ok := []string{"svc-cmabc123", "api.internal", "2fa.internal", "9.internal", strings.Repeat("a", 63) + ".internal"}
	bad := []string{"-api.internal", "api-.internal", "api..internal", ".internal", "api.internal.", "a_b.internal",
		"api internal", strings.Repeat("a", 64) + ".internal", "API\n.internal", "--network=host"}
	for _, a := range ok {
		if err := (RunSpec{Image: "i", Name: "n", Network: "net", Aliases: []string{a}}).Validate(); err != nil {
			t.Errorf("%q: %v", a, err)
		}
	}
	for _, a := range bad {
		if err := (RunSpec{Image: "i", Name: "n", Network: "net", Aliases: []string{a}}).Validate(); err == nil {
			t.Errorf("%q accepted", a)
		}
	}
}

const (
	ctrA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" // gitleaks:allow (fake container id)
	ctrB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" // gitleaks:allow (fake container id)
	ctrC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc" // gitleaks:allow (fake container id)
)

// SEC-2: another service's container holding the domain is disconnected and
// reconnected with its other aliases; the deploying service's own containers
// and containers without the domain are left alone.
func TestReleaseAlias(t *testing.T) {
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		args := strings.Join(c.Args, " ")
		switch {
		case strings.HasPrefix(args, "ps "):
			return ctrA + "\n" + ctrB + "\n" + ctrC + "\n", nil
		case strings.HasPrefix(args, "inspect ") && strings.HasSuffix(args, ctrA):
			// another service (renamed, not redeployed): holds the domain
			return "cmoldoldoldoldoldoldold01\t{\"cp-proj-p1\":{\"Aliases\":[\"svc-cmoldoldoldoldoldoldold01\",\"API.internal\"]},\"other\":{\"Aliases\":[\"x\"]}}\n", nil
		case strings.HasPrefix(args, "inspect ") && strings.HasSuffix(args, ctrB):
			// the deploying service's previous container: kept
			return "cmnewnewnewnewnewnewnew01\t{\"cp-proj-p1\":{\"Aliases\":[\"svc-cmnewnewnewnewnewnewnew01\",\"api.internal\"]}}\n", nil
		case strings.HasPrefix(args, "inspect ") && strings.HasSuffix(args, ctrC):
			// nginx: no domain
			return "\t{\"cp-proj-p1\":{\"Aliases\":null}}\n", nil
		}
		return "", nil
	}}
	got, err := newDocker(r).ReleaseAlias(context.Background(), "cp-proj-p1", "api.internal", "cmnewnewnewnewnewnewnew01")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{ctrA}) {
		t.Fatalf("released %v", got)
	}
	cmds := r.Commands()
	want := []string{
		"docker network disconnect cp-proj-p1 " + ctrA,
		"docker network connect --alias svc-cmoldoldoldoldoldoldold01 cp-proj-p1 " + ctrA,
	}
	for _, w := range want {
		if !slices.Contains(cmds, w) {
			t.Fatalf("missing %q in %v", w, cmds)
		}
	}
	if !slices.Contains(cmds, "docker ps -a -q --no-trunc --filter network=cp-proj-p1") {
		t.Fatalf("ps call %v", cmds)
	}
	for _, c := range cmds {
		if strings.Contains(c, ctrB) && strings.Contains(c, "network") {
			t.Fatalf("own container touched: %q", c)
		}
	}
}

// A container removed between ps and inspect is skipped; any other error
// fails; bad arguments are refused before docker runs.
func TestReleaseAliasErrors(t *testing.T) {
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Args[0] == "ps" {
			return ctrA + "\n", nil
		}
		return "", errors.New("Error: No such object: " + ctrA)
	}}
	if got, err := newDocker(r).ReleaseAlias(context.Background(), "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01"); err != nil || len(got) != 0 {
		t.Fatalf("gone container: %v %v", got, err)
	}
	r = &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Args[0] == "ps" {
			return "", errors.New("daemon down")
		}
		return "", nil
	}}
	if _, err := newDocker(r).ReleaseAlias(context.Background(), "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01"); err == nil {
		t.Fatal("ps error swallowed")
	}
	r = &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if c.Args[0] == "ps" {
			return "not-an-id\n", nil
		}
		return "", nil
	}}
	if _, err := newDocker(r).ReleaseAlias(context.Background(), "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01"); err == nil {
		t.Fatal("bad id accepted")
	}
	for _, args := range [][3]string{{"-net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01"}, {"net", "-x.internal", "cmsvcsvcsvcsvcsvcsvcsvc01"}, {"net", "api.internal", "bad id"}} {
		r = &testutil.FakeRunner{}
		if _, err := newDocker(r).ReleaseAlias(context.Background(), args[0], args[1], args[2]); err == nil || len(r.Commands()) != 0 {
			t.Fatalf("%v: err %v, calls %v", args, err, r.Commands())
		}
	}
}

// STAFF-1/SEC-2: a failed reconnect is retried on a context the activity's
// cancel cannot end, and still failing it says how to reconnect by hand.
func TestReleaseAliasReconnect(t *testing.T) {
	old := reconnectBackoff
	reconnectBackoff = time.Millisecond
	t.Cleanup(func() { reconnectBackoff = old })
	holder := func(c testutil.Call) (string, bool) {
		switch c.Args[0] {
		case "ps":
			return ctrA + "\n", true
		case "inspect":
			return "cmoldoldoldoldoldoldold01\t{\"net\":{\"Aliases\":[\"svc-cmoldoldoldoldoldoldold01\",\"api.internal\"]}}\n", true
		}
		return "", false
	}

	// Cancelled between disconnect and connect, connect fails once: retried and done.
	ctx, cancel := context.WithCancel(context.Background())
	connects := 0
	r := &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if out, ok := holder(c); ok {
			return out, nil
		}
		if c.Args[1] == "disconnect" {
			cancel()
			return "", nil
		}
		connects++
		if ctx.Err() != nil && connects == 1 {
			return "", errors.New("daemon busy")
		}
		return "", nil
	}}
	got, err := newDocker(r).ReleaseAlias(ctx, "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01")
	if err != nil || !slices.Equal(got, []string{ctrA}) || connects != 2 {
		t.Fatalf("retry: released %v, err %v, connects %d", got, err, connects)
	}

	// Always failing: an error naming the container and the manual command.
	connects = 0
	r = &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if out, ok := holder(c); ok {
			return out, nil
		}
		if c.Args[1] == "connect" {
			connects++
			return "", errors.New("daemon down")
		}
		return "", nil
	}}
	_, err = newDocker(r).ReleaseAlias(context.Background(), "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01")
	if err == nil || !strings.Contains(err.Error(), "docker network connect --alias svc-cmoldoldoldoldoldoldold01 net "+ctrA) || connects != reconnectAttempts {
		t.Fatalf("persistent failure: err %v, connects %d", err, connects)
	}

	// "is not connected" on disconnect: skipped, nothing reconnected.
	r = &testutil.FakeRunner{Handle: func(c testutil.Call) (string, error) {
		if out, ok := holder(c); ok {
			return out, nil
		}
		if c.Args[1] == "disconnect" {
			return "", errors.New("Error response from daemon: container " + ctrA + " is not connected to network net")
		}
		t.Fatalf("unexpected %v", c.Args)
		return "", nil
	}}
	got, err = newDocker(r).ReleaseAlias(context.Background(), "net", "api.internal", "cmsvcsvcsvcsvcsvcsvcsvc01")
	if err != nil || len(got) != 0 {
		t.Fatalf("not connected: %v %v", got, err)
	}
}
