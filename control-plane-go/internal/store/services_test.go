package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

func fullSettings() store.ServiceSettings {
	return store.ServiceSettings{
		RootDirectory:      ptr("apps/api"),
		Builder:            ptr("railpack"),
		DockerfilePath:     ptr("docker/Dockerfile"),
		BuildCommand:       ptr("npm run build"),
		StartCommand:       ptr("npm start"),
		PreDeployCommand:   ptr("npm run migrate"),
		HealthcheckPath:    ptr("/healthz"),
		HealthcheckTimeout: ptr(120),
		RestartPolicy:      "always",
		RestartMaxRetries:  ptr(3),
		TargetPort:         ptr(8081),
		Image:              ptr("nginx:1.27"),
	}
}

func TestServiceSettingsDefaultsAndJSON(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	svc, err := st.GetService(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	s := svc.Settings
	if s.Builder == nil || *s.Builder != "auto" || s.RestartPolicy != "on_failure" ||
		s.RestartMaxRetries == nil || *s.RestartMaxRetries != 10 || s.RootDirectory != nil ||
		s.TargetPort != nil || s.HealthcheckTimeout != nil || s.Image != nil {
		t.Fatalf("defaults: %+v", s)
	}
	b, _ := json.Marshal(svc)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	settings, ok := m["settings"].(map[string]any)
	if !ok {
		t.Fatalf("no settings object in %s", b)
	}
	for _, k := range []string{"rootDirectory", "dockerfilePath", "buildCommand", "startCommand",
		"preDeployCommand", "healthcheckPath", "healthcheckTimeout", "targetPort", "image"} {
		if v, has := settings[k]; !has || v != nil {
			t.Errorf("settings.%s = %v (present %v), want null", k, v, has)
		}
	}
	if settings["builder"] != "auto" || settings["restartPolicy"] != "on_failure" || settings["restartMaxRetries"] != float64(10) {
		t.Fatalf("settings JSON: %v", settings)
	}
	if len(settings) != 12 {
		t.Fatalf("settings has %d keys: %v", len(settings), settings)
	}
}

func TestServiceSettingsRoundTrip(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	want := fullSettings()
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, want); err != nil {
		t.Fatal(err)
	}
	svc, err := st.GetService(ctx, f.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(svc.Settings)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("settings:\n got %s\nwant %s", gotJSON, wantJSON)
	}
	var m map[string]any
	b, _ := json.Marshal(svc)
	_ = json.Unmarshal(b, &m)
	if m["settings"].(map[string]any)["rootDirectory"] != "apps/api" {
		t.Fatalf("JSON: %s", b)
	}
	// Every read path carries the settings.
	owned, err := st.GetServiceForOwner(ctx, f.ServiceID, f.UserID)
	if err != nil || owned.Settings.TargetPort == nil || *owned.Settings.TargetPort != 8081 {
		t.Fatalf("GetServiceForOwner: %+v %v", owned.Settings, err)
	}
	list, err := st.ListServicesForOwner(ctx, f.UserID, f.ProjectID)
	if err != nil || len(list) != 1 || list[0].Settings.StartCommand == nil || *list[0].Settings.StartCommand != "npm start" {
		t.Fatalf("ListServicesForOwner: %+v %v", list, err)
	}

	// Clearing: nil optional fields become NULL, the NOT NULL ones fall back to their defaults.
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, store.ServiceSettings{}); err != nil {
		t.Fatal(err)
	}
	svc, _ = st.GetService(ctx, f.ServiceID)
	s := svc.Settings
	if s.RootDirectory != nil || s.Image != nil || s.TargetPort != nil || *s.Builder != "auto" ||
		s.RestartPolicy != "on_failure" || *s.RestartMaxRetries != 10 {
		t.Fatalf("cleared: %+v", s)
	}

	if err := st.UpdateServiceSettings(ctx, "missing", want); err != store.ErrNotFound {
		t.Fatalf("missing service: %v", err)
	}
	if err := st.SoftDeleteService(ctx, f.ServiceID); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, want); err != store.ErrNotFound {
		t.Fatalf("deleted service: %v", err)
	}
}

func TestServiceSettingsCheckConstraints(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	cases := map[string]func(*store.ServiceSettings){
		"targetPort 0":            func(s *store.ServiceSettings) { s.TargetPort = ptr(0) },
		"targetPort 70000":        func(s *store.ServiceSettings) { s.TargetPort = ptr(70000) },
		"healthcheckTimeout 0":    func(s *store.ServiceSettings) { s.HealthcheckTimeout = ptr(0) },
		"healthcheckTimeout 601":  func(s *store.ServiceSettings) { s.HealthcheckTimeout = ptr(601) },
		"builder nixpacks":        func(s *store.ServiceSettings) { s.Builder = ptr("nixpacks") },
		"restartPolicy sometimes": func(s *store.ServiceSettings) { s.RestartPolicy = "sometimes" },
		"restartMaxRetries -1":    func(s *store.ServiceSettings) { s.RestartMaxRetries = ptr(-1) },
		"restartMaxRetries 101":   func(s *store.ServiceSettings) { s.RestartMaxRetries = ptr(101) },
	}
	for name, mutate := range cases {
		s := fullSettings()
		mutate(&s)
		if err := st.UpdateServiceSettings(ctx, f.ServiceID, s); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// Bounds are inclusive.
	s := fullSettings()
	s.TargetPort, s.HealthcheckTimeout, s.RestartMaxRetries = ptr(65535), ptr(600), ptr(0)
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, s); err != nil {
		t.Fatalf("upper bounds: %v", err)
	}
	s.TargetPort, s.HealthcheckTimeout, s.RestartMaxRetries = ptr(1), ptr(1), ptr(100)
	if err := st.UpdateServiceSettings(ctx, f.ServiceID, s); err != nil {
		t.Fatalf("lower bounds: %v", err)
	}
}

func TestEnumValuesAfterMigrate(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeRedis)
	for _, typ := range []string{store.TypeApp, store.TypeImage, store.TypePostgres, store.TypeMySQL} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO "Service" ("id", "projectId", "name", "serviceType") VALUES ($1, $2, $3, $4::text::"ServiceType")`,
			"enum-"+typ+"-"+f.ProjectID, f.ProjectID, typ, typ); err != nil {
			t.Fatalf("insert %s: %v", typ, err)
		}
		svc, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: typ, ServiceType: typ, Branch: "main"})
		if err != nil || svc.ServiceType != typ {
			t.Fatalf("CreateService %s: %+v %v", typ, svc, err)
		}
	}
}

// STAFF-4 (Task 11): GetServiceForUpdate locks the row, so a second
// transaction's read waits for the first to commit and sees its write.
func TestGetServiceForUpdateLocksTheRow(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- st.InTx(ctx, func(tx *store.Store) error {
			svc, err := tx.GetServiceForUpdate(ctx, f.ServiceID)
			if err != nil {
				return err
			}
			close(locked)
			<-release
			v := "first"
			svc.Settings.StartCommand = &v
			return tx.UpdateServiceSettings(ctx, f.ServiceID, svc.Settings)
		})
	}()
	<-locked
	second := make(chan store.Service, 1)
	go func() {
		_ = st.InTx(ctx, func(tx *store.Store) error {
			svc, err := tx.GetServiceForUpdate(ctx, f.ServiceID)
			second <- svc
			return err
		})
	}()
	select {
	case <-second:
		t.Fatal("second FOR UPDATE read did not wait for the lock")
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := <-second
	if got.Settings.StartCommand == nil || *got.Settings.StartCommand != "first" {
		t.Fatalf("second read did not see the first write: %+v", got.Settings)
	}
	if _, err := st.GetServiceForUpdate(ctx, "cmissingsvc000000000"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestUpdateServiceSource(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	if err := st.UpdateServiceSource(ctx, f.ServiceID, ptr("https://github.com/x/z.git"), "dev"); err != nil {
		t.Fatal(err)
	}
	svc, err := st.GetService(ctx, f.ServiceID)
	if err != nil || *svc.RepoURL != "https://github.com/x/z.git" || svc.Branch != "dev" {
		t.Fatalf("%+v %v", svc, err)
	}
	if err := st.UpdateServiceSource(ctx, "cmissingsvc000000000", nil, "main"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}
