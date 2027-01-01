package build

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"infrapilot/internal/store"
)

// SEC-1: a build step that prints a mounted secret puts it in buildx's
// stderr, and the stderr tail is in the error. Every error BuildAndPush
// returns (buildx, push, builder creation) is scrubbed of the variable
// values in the forms a tool prints them, and of the token.
func TestBuildAndPushScrubsValuesFromBuildErrors(t *testing.T) {
	val := `s3ntinel-"VALUE"-9f`
	q := strconv.Quote(val)
	stderr := "#7 0.039 connecting with " + val + " failed\n" + q + "\n{\"v\":" + q + "}\ntoken ghp_tok3n"
	fail := errors.New("docker buildx: exit status 1: " + stderr)
	cases := map[string]struct {
		typ   string
		extra map[string]string
		set   func(*detectRunner)
	}{
		"railpack build": {typ: store.TypeApp, set: func(d *detectRunner) { d.buildErr = fail }},
		"dockerfile build": {typ: store.TypeDocker, extra: map[string]string{"Dockerfile": "FROM busybox:1.36\n"},
			set: func(d *detectRunner) { d.buildErr = fail }},
		"push":           {typ: store.TypeApp, set: func(d *detectRunner) { d.pushErr = fail }},
		"create builder": {typ: store.TypeApp, set: func(d *detectRunner) { d.ensureErr = fail }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newDetectRunner(t, "express", "express", tc.extra)
			tc.set(r)
			var logs bytes.Buffer
			s := appSpec(t, tc.typ)
			s.BuildEnv = map[string]string{"MY_SECRET": val}
			_, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
			if err == nil {
				t.Fatal("no error")
			}
			for _, leak := range []string{"s3ntinel", "ghp_tok3n"} {
				if strings.Contains(err.Error(), leak) || strings.Contains(logs.String(), leak) {
					t.Fatalf("%s leaked: %v\nlogs:\n%s", leak, err, logs.String())
				}
			}
			if !strings.Contains(err.Error(), "[redacted]") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// Plan 4 P2-6 STAFF-2 (a): the parts a reference resolved to (a referenced
// database's password) are scrubbed like a variable value, though no
// variable holds exactly that value (BuildEnv holds the resolved URL).
func TestBuildAndPushScrubsScrubValues(t *testing.T) {
	const pw = "s3ntinel-ref-pw-77" // gitleaks:allow
	fail := errors.New("docker buildx: exit status 1: auth failed for " + pw)
	r := newDetectRunner(t, "express", "express", nil)
	r.buildErr = fail
	var logs bytes.Buffer
	s := appSpec(t, store.TypeApp)
	s.BuildEnv = map[string]string{"DATABASE_URL": "postgresql://postgres:" + pw + "@db.internal:5432/app"}
	s.ScrubValues = []string{pw}
	_, err := secretsBuilder(r.FakeRunner, &logs).BuildAndPush(context.Background(), s)
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(err.Error(), "s3ntinel") || strings.Contains(logs.String(), "s3ntinel") {
		t.Fatalf("leaked: %v\nlogs:\n%s", err, logs.String())
	}
}
