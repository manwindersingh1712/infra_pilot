package build

import (
	"context"
	"slices"
	"strings"
	"testing"

	"infrapilot/internal/store"
)

// Task 5 PROD-1: when railway.json chose the builder, the hint says so.
func TestDetectMissingDockerfileFromRepoConfig(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "railway.json", `{"build":{"builder":"DOCKERFILE","dockerfilePath":"ops/Dockerfile"}}`)
	r := fakePrepare(t, "express", nil)
	_, err := newDetectBuilder(r).Detect(context.Background(), e.input(store.ServiceSettings{}))
	df := detectFailed(t, err)
	want := "railway.json sets the builder to DOCKERFILE, but no Dockerfile was found at ops/Dockerfile. Add a Dockerfile there, or change build.builder in railway.json."
	if !slices.Equal(df.Hints, []string{want}) {
		t.Fatalf("hints = %q", df.Hints)
	}
}

// Task 6 PROD-1: `ARG K` where K is a service variable gets a hint naming
// the key, never the value; other ARGs and variables get none.
func TestDetectArgHint(t *testing.T) {
	e := newDetectEnv(t, "express")
	e.write(t, "Dockerfile", "FROM busybox:1.36\narg NPM_TOKEN\nARG OTHER=1 API_KEY=x # c\nARG NPM_TOKEN\nRUN echo $NPM_TOKEN\n")
	in := e.input(store.ServiceSettings{})
	in.BuildEnv = map[string]string{"NPM_TOKEN": "s3ntinel-VALUE-9f", "API_KEY": "another-value-1", "UNUSED": "zzzzzzzzzz"}
	res, err := newDetectBuilder(fakePrepare(t, "express", nil)).Detect(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if res.Builder != BuilderDockerfile || len(res.Hints) != 2 {
		t.Fatalf("builder %q hints %q", res.Builder, res.Hints)
	}
	want := "`NPM_TOKEN` is a service variable, but builds get variables as secrets, not build args, so `ARG NPM_TOKEN` is empty. Use `RUN --mount=type=secret,id=NPM_TOKEN,env=NPM_TOKEN <cmd>` (with `# syntax=docker/dockerfile:1`)."
	if res.Hints[0] != want || !strings.Contains(res.Hints[1], "`API_KEY`") {
		t.Fatalf("hints = %q", res.Hints)
	}
	for _, h := range res.Hints {
		if strings.Contains(h, "s3ntinel") || strings.Contains(h, "another-value") {
			t.Fatalf("value in hint %q", h)
		}
	}
}

func TestArgNames(t *testing.T) {
	for line, want := range map[string][]string{
		"ARG A":        {"A"},
		"  arg A=1 B":  {"A", "B"},
		"ARG A # note": {"A"},
		"ARG A \\":     {"A"},
		"RUN ARG A":    nil,
		"ARGS A":       nil,
		"ARG":          nil,
		"ARG =x":       nil,
	} {
		if got := argNames(line); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}
