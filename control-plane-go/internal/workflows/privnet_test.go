package workflows

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"infrapilot/internal/store"
)

// Plan 4 P2-3: every container (apps and managed databases) gets
// <slug>.internal next to svc-<id>, never the bare slug; another service's
// container that still holds the domain is released first (SEC-2).
func TestRunContainerPrivateDomainAlias(t *testing.T) {
	for _, typ := range []string{store.TypeApp, store.TypeRedis} {
		t.Run(typ, func(t *testing.T) {
			e := newEnv(t)
			j := e.job(t, typ)
			if typ == store.TypeApp {
				image := "reg:5001/" + j.ServiceID + ":main"
				j.Image = &image
			} else {
				_, err := e.run(t, e.acts.EnsureCredentials, j)
				mustT(t, err)
			}
			if j.Slug == "" {
				t.Fatal("seeded service has no slug")
			}
			net := "cp-proj-" + j.ProjectID
			if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: net, Volume: "cp-vol-" + j.ServiceID}); err != nil {
				t.Fatal(err)
			}
			s := e.docker.specs[0]
			want := []string{"svc-" + j.ServiceID, j.Slug + ".internal"}
			if !slices.Equal(s.Aliases, want) {
				t.Fatalf("aliases %v, want %v", s.Aliases, want)
			}
			if slices.Contains(s.Aliases, j.Slug) {
				t.Fatal("the bare slug must never be an alias")
			}
			rel := "release " + net + " " + j.Slug + ".internal keep " + j.ServiceID
			i, k := slices.Index(e.docker.calls, rel), slices.Index(e.docker.calls, "run "+s.Name)
			if i < 0 || k < 0 || i > k {
				t.Fatalf("calls %v: want %q before the run", e.docker.calls, rel)
			}
		})
	}
}

// A job without a slug (a history from before P2-2) gets the slug from the
// store, once, like its system variables; when that read fails it gets
// svc-<id> only and releases nothing.
func TestRunContainerNoSlugNoDomain(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image, j.Slug, j.ServiceName = &image, "", ""
	j.DeploymentID = "missing-deployment"
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "cp-proj-" + j.ProjectID}); err != nil {
		t.Fatal(err)
	}
	if s := e.docker.specs[0]; !slices.Equal(s.Aliases, []string{"svc-" + j.ServiceID}) {
		t.Fatalf("aliases %v", s.Aliases)
	}
	for _, c := range e.docker.calls {
		if strings.HasPrefix(c, "release ") {
			t.Fatalf("unexpected %q", c)
		}
	}
}

// A failed release fails the run before the container starts (retryable).
func TestRunContainerReleaseError(t *testing.T) {
	e := newEnv(t)
	j := e.job(t, store.TypeApp)
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	e.docker.releaseErr = errors.New("docker down")
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "cp-proj-" + j.ProjectID}); err == nil || isNonRetryable(err) {
		t.Fatalf("err %v, want a retryable error", err)
	}
	if len(e.docker.specs) != 0 {
		t.Fatal("the container ran")
	}
}

// P2-2 STAFF-3: one source for the slug. A rename while the deploy builds
// does not reach the build: BuildImage takes the name and slug the deploy
// loaded at its start (BuildInput), like RunContainer's alias and its
// INFRAPILOT_PRIVATE_DOMAIN.
func TestRenameMidDeployUsesStartSnapshot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	j := e.job(t, store.TypeApp)
	oldDomain := j.Slug + ".internal"
	if _, err := e.st.RenameService(ctx, j.ServiceID, "renamed-mid-deploy"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID, ServiceName: j.ServiceName, Slug: j.Slug}); err != nil {
		t.Fatal(err)
	}
	if got := e.builder.specs[0].SystemEnv[VarPrivateDomain]; got != oldDomain {
		t.Fatalf("build INFRAPILOT_PRIVATE_DOMAIN %q, want %q", got, oldDomain)
	}
	if got := e.builder.specs[0].SystemEnv[VarServiceName]; got != j.ServiceName {
		t.Fatalf("build INFRAPILOT_SERVICE_NAME %q, want %q", got, j.ServiceName)
	}
	image := "reg:5001/" + j.ServiceID + ":main"
	j.Image = &image
	if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "cp-proj-" + j.ProjectID}); err != nil {
		t.Fatal(err)
	}
	// The variables keep the start snapshot; the alias does not (STAFF-2):
	// the service no longer owns the old slug, so neither the domain nor
	// the release (see TestRunContainerSlugChangedOrDeleted).
	s := e.docker.specs[0]
	if !slices.Equal(s.Aliases, []string{"svc-" + j.ServiceID}) || s.Env[VarPrivateDomain] != oldDomain {
		t.Fatalf("aliases %v, env domain %q, want %q", s.Aliases, s.Env[VarPrivateDomain], oldDomain)
	}

	// A history from before this change sends only the deployment id: the
	// build keeps reading the store (the P2-2 behaviour).
	if _, err := e.run(t, e.acts.BuildImage, BuildInput{DeploymentID: j.DeploymentID}); err != nil {
		t.Fatal(err)
	}
	if got := e.builder.specs[1].SystemEnv[VarPrivateDomain]; got != "renamed-mid-deploy.internal" {
		t.Fatalf("legacy input domain %q", got)
	}
}

// P2-3 STAFF-2/SEC-1: the slug the deploy loaded at its start may no longer
// be the service's (renamed meanwhile, the old slug maybe taken by another
// service) or the service may be deleted. Then the container gets svc-<id>
// only and nothing is released: the old domain is never taken from the
// service that owns it now. INFRAPILOT_* keep the start snapshot.
func TestRunContainerSlugChangedOrDeleted(t *testing.T) {
	for _, tc := range []string{"renamed", "deleted"} {
		t.Run(tc, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			j := e.job(t, store.TypeApp)
			image := "reg:5001/" + j.ServiceID + ":main"
			j.Image = &image
			if tc == "renamed" {
				_, err := e.st.RenameService(ctx, j.ServiceID, "web-renamed")
				mustT(t, err)
			} else {
				mustT(t, e.st.SoftDeleteService(ctx, j.ServiceID))
			}
			if _, err := e.run(t, e.acts.RunContainer, RunInput{Job: j, Network: "cp-proj-" + j.ProjectID}); err != nil {
				t.Fatal(err)
			}
			s := e.docker.specs[0]
			if !slices.Equal(s.Aliases, []string{"svc-" + j.ServiceID}) {
				t.Fatalf("aliases %v, want svc-<id> only", s.Aliases)
			}
			if s.Env[VarPrivateDomain] != j.Slug+".internal" {
				t.Fatalf("env domain %q", s.Env[VarPrivateDomain])
			}
			for _, c := range e.docker.calls {
				if strings.HasPrefix(c, "release ") {
					t.Fatalf("unexpected %q", c)
				}
			}
		})
	}
}
