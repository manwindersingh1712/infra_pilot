package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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
	owned, err := st.GetServiceFor(ctx, f.ServiceID, f.UserID, store.RoleViewer)
	if err != nil || owned.Settings.TargetPort == nil || *owned.Settings.TargetPort != 8081 {
		t.Fatalf("GetServiceForOwner: %+v %v", owned.Settings, err)
	}
	list, err := st.ListServicesFor(ctx, f.UserID, f.ProjectID, store.RoleViewer)
	if err != nil || len(list) != 1 || list[0].Settings.StartCommand == nil || *list[0].Settings.StartCommand != "npm start" {
		t.Fatalf("ListServicesFor: %+v %v", list, err)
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
			`INSERT INTO "Service" ("id", "projectId", "name", "serviceType", "slug") VALUES ($1, $2, $3, $4::text::"ServiceType", $1)`,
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

// Plan 5: a renamed repository's URL is stored only over the URL the build
// read, and only while the service is linked to the repository it built (Task
// 5 review, SEC-R2).
func TestUpdateRepoURLIfUnchanged(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f, other := testutil.Seed(t, st, store.TypeApp), testutil.Seed(t, st, store.TypeApp)
	const old, renamed = "https://github.com/example/app.git", "https://github.com/example/renamed.git"
	const repoID = int64(55)
	update := func(id, from string, want bool) {
		t.Helper()
		if ok, err := st.UpdateRepoURLIfUnchanged(ctx, id, from, renamed, repoID); err != nil || ok != want {
			t.Fatalf("update from %s = %v, %v, want %v", from, ok, err, want)
		}
	}
	update(f.ServiceID, old, false) // not linked (any more)
	mustLink(t, st, f.UserID, 100)
	mustSetGithub(t, st, f.ServiceID, 77, 100, false)
	update(f.ServiceID, old, false) // linked to another repository meanwhile
	mustSetGithub(t, st, f.ServiceID, repoID, 100, false)
	mustLink(t, st, other.UserID, 101)
	mustSetGithub(t, st, other.ServiceID, repoID, 101, false)
	update(f.ServiceID, "https://github.com/x/changed-meanwhile", false)
	if svc := getService(t, st, f.ServiceID); *svc.RepoURL != old {
		t.Fatalf("repo url %s", *svc.RepoURL)
	}
	update(f.ServiceID, old, true)
	if svc := getService(t, st, f.ServiceID); *svc.RepoURL != renamed || svc.Branch != "main" {
		t.Fatalf("service %+v", svc)
	}
	if svc := getService(t, st, other.ServiceID); *svc.RepoURL != old {
		t.Fatalf("another service changed: %s", *svc.RepoURL)
	}
	if err := st.SoftDeleteService(ctx, other.ServiceID); err != nil {
		t.Fatal(err)
	}
	update(other.ServiceID, old, false)
}

// P2-1: Slugify must give exactly what migration 00006's backfill gives
// (TestMigration00006RailwayData pins the same inputs).
func TestSlugify(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Web", "web"},
		{"web!!", "web"},
		{"web-2", "web-2"},
		{"  My API  v2 ", "my-api-v2"},
		{"Café Ünïcode", "caf-n-code"},
		{"日本語", "svc"},
		{"---", "svc"},
		{"", "svc"},
		{"KELVIN \u212a", "kelvin"}, // the Kelvin sign is not ASCII: no lowercasing to k
		{strings.Repeat("a", 39) + "-" + strings.Repeat("b", 20), strings.Repeat("a", 39)},
		{strings.Repeat("x", 45), strings.Repeat("x", 40)},
		{"a__b", "a-b"},
		{"Shared", "shared"}, // the base slug; reservation is CreateService's and RenameService's job
	} {
		if got := store.Slugify(c.in); got != c.want {
			t.Errorf("Slugify(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// P2-1: CreateService stores Slugify(name); a clash with a live service of
// the project is ErrNameTaken, a soft-deleted one or another project's is not.
// RenameService recomputes the slug in the same statement.
func TestServiceSlugCreateAndRename(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp) // "svc"
	svc, err := st.GetService(ctx, f.ServiceID)
	if err != nil || svc.Slug != "svc" {
		t.Fatalf("seeded slug: %+v %v", svc, err)
	}
	web, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "My Web", ServiceType: store.TypeRedis, Branch: "main"})
	if err != nil || web.Slug != "my-web" {
		t.Fatalf("create: %+v %v", web, err)
	}
	if _, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "my web", ServiceType: store.TypeRedis, Branch: "main"}); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("clash on create: %v", err)
	}
	other := testutil.Seed(t, st, store.TypeApp)
	if _, err := st.CreateService(ctx, store.NewService{ProjectID: other.ProjectID, Name: "my-web", ServiceType: store.TypeRedis, Branch: "main"}); err != nil {
		t.Fatalf("same slug in another project: %v", err)
	}

	// Rename: new name and slug; clash; renaming to its own slug is fine.
	got, err := st.RenameService(ctx, f.ServiceID, "API Server")
	if err != nil || got.Name != "API Server" || got.Slug != "api-server" {
		t.Fatalf("rename: %+v %v", got, err)
	}
	if _, err := st.RenameService(ctx, f.ServiceID, "MY-WEB"); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("rename clash: %v", err)
	}
	if got, err := st.RenameService(ctx, f.ServiceID, "api server"); err != nil || got.Slug != "api-server" || got.Name != "api server" {
		t.Fatalf("rename to own slug: %+v %v", got, err)
	}
	if again, _ := st.GetService(ctx, f.ServiceID); again.Slug != "api-server" {
		t.Fatalf("stored slug %q", again.Slug)
	}

	// A soft-deleted service never blocks its slug.
	if err := st.SoftDeleteService(ctx, web.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RenameService(ctx, f.ServiceID, "my web"); err != nil {
		t.Fatalf("rename onto a deleted service's slug: %v", err)
	}
	if _, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "My Web", ServiceType: store.TypeRedis, Branch: "main"}); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("the renamed service holds my-web now: %v", err)
	}
	if _, err := st.RenameService(ctx, web.ID, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rename a deleted service: %v", err)
	}
	if _, err := st.RenameService(ctx, "cmissingsvc000000000", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("rename a missing service: %v", err)
	}
}

func TestSlugCandidate(t *testing.T) {
	x := strings.Repeat("x", 45)
	for _, c := range []struct {
		base string
		n    int
		want string
	}{
		{"web", 1, "web"},
		{"web", 2, "web-2"},
		{"web", 10, "web-10"},
		{x, 2, strings.Repeat("x", 38) + "-2"},
		{x, 10, strings.Repeat("x", 37) + "-10"},
		{strings.Repeat("a", 37) + "-bb", 2, strings.Repeat("a", 37) + "-2"}, // dash trimmed from the cut
	} {
		if got := store.SlugCandidate(c.base, c.n); got != c.want {
			t.Errorf("SlugCandidate(%q, %d) = %q, want %q", c.base, c.n, got, c.want)
		}
	}
}

// CTO P2-1 ruling 1: a defaulted name (AutoName) takes the first free
// candidate, name and slug both "redis-2" for n >= 2; a typed duplicate is
// ErrNameTaken; reserved slugs are skipped (ruling 2).
func TestCreateServiceAutoName(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	mk := func(name string, auto bool) (store.Service, error) {
		return st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: name, ServiceType: store.TypeRedis, Branch: "main", AutoName: auto})
	}
	for i, want := range []string{"redis", "redis-2", "redis-3"} {
		got, err := mk("redis", true)
		if err != nil || got.Name != want || got.Slug != want {
			t.Fatalf("auto create %d: %+v %v", i, got, err)
		}
	}
	if _, err := mk("redis", false); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("typed clash: %v", err)
	}
	long := strings.Repeat("l", 45)
	if got, err := mk(long, true); err != nil || got.Name != long || got.Slug != strings.Repeat("l", 40) {
		t.Fatalf("long auto 1: %+v %v", got, err)
	}
	if got, err := mk(long, true); err != nil || got.Slug != strings.Repeat("l", 38)+"-2" || got.Name != got.Slug {
		t.Fatalf("long auto 2: %+v %v", got, err)
	}
	// Reserved: typed is refused, defaulted skips n = 1.
	if _, err := mk("Shared", false); !errors.Is(err, store.ErrNameReserved) {
		t.Fatalf("typed reserved: %v", err)
	}
	if got, err := mk("shared", true); err != nil || got.Slug != "shared-2" || got.Name != "shared-2" {
		t.Fatalf("defaulted reserved: %+v %v", got, err)
	}
}

// Ruling 1: concurrent defaulted creates end with distinct slugs or, past
// the retry bound, ErrNameTaken; never another error.
func TestCreateServiceAutoNameConcurrent(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	const n = 8
	errs := make(chan error, n)
	slugs := make(chan string, n)
	for range n {
		go func() {
			svc, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "redis", ServiceType: store.TypeRedis, Branch: "main", AutoName: true})
			if err == nil {
				slugs <- svc.Slug
			}
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil && !errors.Is(err, store.ErrNameTaken) {
			t.Fatalf("concurrent create: %v", err)
		}
	}
	close(slugs)
	seen := map[string]bool{}
	for s := range slugs {
		if seen[s] {
			t.Fatalf("duplicate slug %q", s)
		}
		seen[s] = true
	}
	// STAFF-R1-1: a caller that gives up lost each of its 5 attempts to a
	// different committed insert, so at least 5 succeed (without the retry,
	// one success could be all).
	if len(seen) < 5 {
		t.Fatalf("only %d of %d concurrent defaulted creates succeeded", len(seen), n)
	}
}

// CTO P2-1 ruling 3: a rename keeps a stored slug that is a candidate of the
// new name's base; else a reserved base is ErrNameReserved; else the base
// (ErrNameTaken on a clash, no suffix).
func TestRenameServiceKeepsCandidateSlug(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	mk := func(name string) store.Service {
		s, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: name, ServiceType: store.TypeRedis, Branch: "main", AutoName: true})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	mk("web")
	twin := mk("web") // web-2
	if twin.Slug != "web-2" {
		t.Fatalf("twin slug %q", twin.Slug)
	}
	got, err := st.RenameService(ctx, twin.ID, "Web")
	if err != nil || got.Slug != "web-2" || got.Name != "Web" {
		t.Fatalf("cosmetic rename: %+v %v", got, err)
	}
	if _, err := st.RenameService(ctx, twin.ID, "Shared"); !errors.Is(err, store.ErrNameReserved) {
		t.Fatalf("rename to reserved: %v", err)
	}
	if got, err = st.RenameService(ctx, twin.ID, "api"); err != nil || got.Slug != "api" {
		t.Fatalf("real rename: %+v %v", got, err)
	}
	if _, err := st.RenameService(ctx, twin.ID, "web"); !errors.Is(err, store.ErrNameTaken) {
		t.Fatalf("rename onto the older service: %v", err)
	}
	sh := mk("shared") // shared-2
	if got, err = st.RenameService(ctx, sh.ID, "Shared"); err != nil || got.Slug != "shared-2" {
		t.Fatalf("shared-2 renamed to Shared keeps its slug: %+v %v", got, err)
	}
	long := strings.Repeat("l", 45)
	mk(long)
	cut := mk(long) // l*38-2
	if got, err = st.RenameService(ctx, cut.ID, strings.ToUpper(long)); err != nil || got.Slug != cut.Slug {
		t.Fatalf("cut candidate kept: %+v %v", got, err)
	}
	// Only SlugCandidate(base, n >= 2) counts: a stored web-1 or web-02 (set by
	// hand here) is not a candidate of "web", so the rename takes the base.
	for _, odd := range []string{"web-1", "web-02"} {
		o := mk("odd " + odd)
		if _, err := pool.Exec(ctx, `UPDATE "Service" SET "slug" = $2 WHERE "id" = $1`, o.ID, odd); err != nil {
			t.Fatal(err)
		}
		if got, err = st.RenameService(ctx, o.ID, "web"); !errors.Is(err, store.ErrNameTaken) {
			t.Fatalf("%s renamed to web: %+v %v", odd, got, err)
		}
	}
}

// Plan 4 P2-7: an image service is created with its image; an empty
// service (an app without a repo) has none of either.
func TestCreateImageAndEmptyService(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	img, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "web", ServiceType: store.TypeImage,
		Branch: "main", Image: ptr("nginx:alpine")})
	if err != nil || img.Settings.Image == nil || *img.Settings.Image != "nginx:alpine" || img.RepoURL != nil {
		t.Fatalf("image service: %+v %v", img, err)
	}
	got, err := st.GetService(ctx, img.ID)
	if err != nil || got.Settings.Image == nil || *got.Settings.Image != "nginx:alpine" {
		t.Fatalf("read back: %+v %v", got.Settings, err)
	}
	empty, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "blank", ServiceType: store.TypeApp, Branch: "main"})
	if err != nil || empty.RepoURL != nil || empty.Settings.Image != nil {
		t.Fatalf("empty service: %+v %v", empty, err)
	}
}
