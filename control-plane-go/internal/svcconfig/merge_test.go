package svcconfig

import (
	"encoding/json"
	"reflect"
	"testing"

	"infrapilot/internal/store"
)

func TestMergeRepoWins(t *testing.T) {
	eff := Merge(store.ServiceSettings{StartCommand: sp("a")}, RepoConfig{StartCommand: sp("b"), Source: "railway.json"})
	if *eff.Settings.StartCommand != "b" || eff.Origin["startCommand"] != "railway.json" {
		t.Fatalf("got %v %v", *eff.Settings.StartCommand, eff.Origin["startCommand"])
	}
}

func TestMergeDashboardOnly(t *testing.T) {
	eff := Merge(store.ServiceSettings{StartCommand: sp("a")}, RepoConfig{})
	if *eff.Settings.StartCommand != "a" || eff.Origin["startCommand"] != "dashboard" {
		t.Fatalf("got %v %v", *eff.Settings.StartCommand, eff.Origin["startCommand"])
	}
}

func TestMergeNeither(t *testing.T) {
	eff := Merge(store.ServiceSettings{}, RepoConfig{})
	if eff.Settings.StartCommand != nil || eff.Origin["startCommand"] != "default" {
		t.Fatalf("got %v %v", eff.Settings.StartCommand, eff.Origin["startCommand"])
	}
}

// Every settings field has an origin, so the UI can label each one.
func TestMergeOriginForEveryField(t *testing.T) {
	eff := Merge(store.ServiceSettings{}, RepoConfig{})
	b, err := json.Marshal(store.ServiceSettings{})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if len(eff.Origin) != len(fields) {
		t.Fatalf("origin has %d fields, settings %d: %v", len(eff.Origin), len(fields), eff.Origin)
	}
	for f := range fields {
		if eff.Origin[f] != OriginDefault {
			t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
		}
	}
}

// STAFF-4: the NOT NULL settings always carry a dashboard value. Nil or the
// column default is "default"; another value "dashboard"; a repo value its
// file, even when it equals the default.
func TestMergeNotNullOrigins(t *testing.T) {
	t.Run("untouched service (store defaults)", func(t *testing.T) {
		eff := Merge(store.ServiceSettings{Builder: sp("auto"), RestartPolicy: "on_failure", RestartMaxRetries: ip(10)}, RepoConfig{})
		for _, f := range []string{"builder", "restartPolicy", "restartMaxRetries"} {
			if eff.Origin[f] != OriginDefault {
				t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
			}
		}
	})
	t.Run("nil gives default values", func(t *testing.T) {
		eff := Merge(store.ServiceSettings{}, RepoConfig{})
		s := eff.Settings
		if s.Builder == nil || *s.Builder != "auto" || s.RestartPolicy != "on_failure" || s.RestartMaxRetries == nil || *s.RestartMaxRetries != 10 {
			t.Fatalf("settings = %+v", s)
		}
		for _, f := range []string{"builder", "restartPolicy", "restartMaxRetries"} {
			if eff.Origin[f] != OriginDefault {
				t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
			}
		}
	})
	t.Run("dashboard non-default", func(t *testing.T) {
		eff := Merge(store.ServiceSettings{Builder: sp("railpack"), RestartPolicy: "never", RestartMaxRetries: ip(0)}, RepoConfig{})
		for _, f := range []string{"builder", "restartPolicy", "restartMaxRetries"} {
			if eff.Origin[f] != OriginDashboard {
				t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
			}
		}
		if *eff.Settings.Builder != "railpack" || eff.Settings.RestartPolicy != "never" || *eff.Settings.RestartMaxRetries != 0 {
			t.Fatalf("settings = %+v", eff.Settings)
		}
	})
	t.Run("repo sets the default value", func(t *testing.T) {
		eff := Merge(
			store.ServiceSettings{Builder: sp("railpack"), RestartPolicy: "never", RestartMaxRetries: ip(0)},
			RepoConfig{Builder: sp("auto"), RestartPolicy: sp("on_failure"), RestartMaxRetries: ip(10), Source: "railway.toml"},
		)
		for _, f := range []string{"builder", "restartPolicy", "restartMaxRetries"} {
			if eff.Origin[f] != "railway.toml" {
				t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
			}
		}
		if *eff.Settings.Builder != "auto" || eff.Settings.RestartPolicy != "on_failure" || *eff.Settings.RestartMaxRetries != 10 {
			t.Fatalf("settings = %+v", eff.Settings)
		}
	})
}

// Review Focus 3: a repo railway.json with builder RAILPACK beats a dashboard
// dockerfile choice, and the origin says why.
func TestMergeRepoBuilderOverridesDashboard(t *testing.T) {
	eff := Merge(store.ServiceSettings{Builder: sp("dockerfile")}, RepoConfig{Builder: sp("railpack"), Source: "railway.json"})
	if *eff.Settings.Builder != "railpack" || eff.Origin["builder"] != "railway.json" {
		t.Fatalf("got %v %v", *eff.Settings.Builder, eff.Origin["builder"])
	}
}

func TestMergeFieldsNotInRepoConfig(t *testing.T) {
	dash := store.ServiceSettings{RootDirectory: sp("apps/api"), TargetPort: ip(8080), Image: sp("nginx:1")}
	eff := Merge(dash, RepoConfig{StartCommand: sp("x"), Source: "infrapilot.json"})
	if *eff.Settings.RootDirectory != "apps/api" || *eff.Settings.TargetPort != 8080 || *eff.Settings.Image != "nginx:1" {
		t.Fatalf("settings = %+v", eff.Settings)
	}
	for _, f := range []string{"rootDirectory", "targetPort", "image"} {
		if eff.Origin[f] != OriginDashboard {
			t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
		}
	}
}

func TestMergeAllRepoFields(t *testing.T) {
	repo := wantFull("railway.json")
	eff := Merge(store.ServiceSettings{}, repo)
	want := store.ServiceSettings{
		Builder:            sp("dockerfile"),
		BuildCommand:       sp("npm run build"),
		DockerfilePath:     sp("docker/Dockerfile"),
		StartCommand:       sp("node server.js"),
		PreDeployCommand:   sp("npm run migrate"),
		HealthcheckPath:    sp("/healthz"),
		HealthcheckTimeout: ip(120),
		RestartPolicy:      "always",
		RestartMaxRetries:  ip(3),
	}
	if !reflect.DeepEqual(eff.Settings, want) {
		t.Fatalf("got  %+v\nwant %+v", eff.Settings, want)
	}
	for _, f := range []string{"builder", "buildCommand", "dockerfilePath", "startCommand", "preDeployCommand",
		"healthcheckPath", "healthcheckTimeout", "restartPolicy", "restartMaxRetries"} {
		if eff.Origin[f] != "railway.json" {
			t.Fatalf("origin[%s] = %q", f, eff.Origin[f])
		}
	}
}

// Merge copies values: changing the result never changes the inputs.
func TestMergeDoesNotAlias(t *testing.T) {
	dash := store.ServiceSettings{StartCommand: sp("a"), TargetPort: ip(1)}
	repo := RepoConfig{BuildCommand: sp("b"), Source: "railway.json"}
	eff := Merge(dash, repo)
	*eff.Settings.StartCommand = "changed"
	*eff.Settings.TargetPort = 2
	*eff.Settings.BuildCommand = "changed"
	if *dash.StartCommand != "a" || *dash.TargetPort != 1 || *repo.BuildCommand != "b" {
		t.Fatal("Merge aliases its inputs")
	}
}

func TestEffectiveJSON(t *testing.T) {
	b, err := json.Marshal(Merge(store.ServiceSettings{}, RepoConfig{}))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["settings"]; !ok {
		t.Fatalf("no settings key: %s", b)
	}
	if _, ok := got["origin"]; !ok {
		t.Fatalf("no origin key: %s", b)
	}
}
