package store_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"infrapilot/internal/secrets"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

// P2-1: project (shared) variables are stored as given (the caller encrypts
// with secrets.Box), unique per key (a second Set replaces the value),
// listed masked for the owner only, and deleted by key.
func TestProjectVarsEncryptedRoundTrip(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	box, err := secrets.New(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	const sentinel = "sk_live_SENTINEL_123456"
	enc, err := box.Encrypt(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	v, err := st.SetProjectVar(ctx, f.ProjectID, "API_KEY", enc)
	if err != nil || v.Key != "API_KEY" || v.ProjectID != f.ProjectID || v.Value != enc {
		t.Fatalf("SetProjectVar: %+v %v", v, err)
	}
	m, err := st.ProjectVarMap(ctx, f.ProjectID)
	if err != nil || len(m) != 1 || !strings.HasPrefix(m["API_KEY"], "enc:v1:") {
		t.Fatalf("ProjectVarMap: %v %v", m, err)
	}
	if plain, err := box.Decrypt(m["API_KEY"]); err != nil || plain != sentinel {
		t.Fatalf("decrypt: %q %v", plain, err)
	}

	// A second Set replaces the value (one row per key).
	enc2, _ := box.Encrypt("second")
	if _, err := st.SetProjectVar(ctx, f.ProjectID, "API_KEY", enc2); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProjectVar(ctx, f.ProjectID, "A_FIRST", enc); err != nil {
		t.Fatal(err)
	}
	m, _ = st.ProjectVarMap(ctx, f.ProjectID)
	if plain, _ := box.Decrypt(m["API_KEY"]); plain != "second" || len(m) != 2 {
		t.Fatalf("after replace: %v (%q)", m, plain)
	}

	list, err := st.ListProjectVarsForOwner(ctx, f.ProjectID, f.UserID)
	if err != nil || len(list) != 2 || list[0].Key != "A_FIRST" || list[1].Key != "API_KEY" {
		t.Fatalf("ListProjectVarsForOwner: %+v %v", list, err)
	}
	for _, v := range list {
		if v.Value != store.MaskedValue {
			t.Fatalf("listed value not masked: %+v", v)
		}
	}
	// Another user's project, and a missing one, answer ErrNotFound.
	other := testutil.Seed(t, st, store.TypeApp)
	if _, err := st.ListProjectVarsForOwner(ctx, f.ProjectID, other.UserID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("intruder: %v", err)
	}
	if _, err := st.ListProjectVarsForOwner(ctx, "cmissingproject00000", f.UserID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}
	// An owned project without variables lists [].
	if l, err := st.ListProjectVarsForOwner(ctx, other.ProjectID, other.UserID); err != nil || l == nil || len(l) != 0 {
		t.Fatalf("empty list: %#v %v", l, err)
	}
	// Variables are per project.
	if m, _ := st.ProjectVarMap(ctx, other.ProjectID); len(m) != 0 {
		t.Fatalf("other project sees %v", m)
	}

	if err := st.DeleteProjectVar(ctx, f.ProjectID, "API_KEY"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProjectVar(ctx, f.ProjectID, "API_KEY"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	m, _ = st.ProjectVarMap(ctx, f.ProjectID)
	if _, has := m["API_KEY"]; has || len(m) != 1 {
		t.Fatalf("after delete: %v", m)
	}
	// An unknown project is refused on Set.
	if _, err := st.SetProjectVar(ctx, "cmissingproject00000", "K", enc); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set on a missing project: %v", err)
	}
}

// P2-6: SetProjectVar refuses a value that is not an enc:v1: ciphertext,
// and the error never echoes it.
func TestSetProjectVarRefusesPlaintext(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	const sentinel = "plain-SENTINEL-value-42" // gitleaks:allow
	_, err := st.SetProjectVar(ctx, f.ProjectID, "K", sentinel)
	if !errors.Is(err, store.ErrNotEncrypted) || strings.Contains(err.Error(), sentinel) {
		t.Fatalf("err %v", err)
	}
	if m, _ := st.ProjectVarMap(ctx, f.ProjectID); len(m) != 0 {
		t.Fatalf("stored: %v", m)
	}
}

// GATE-SEC-1 / GATE-STAFF-1: the key-filtered reads return only the named
// keys (no keys: no rows), and the per-project variable reads see only the
// project's live services.
func TestKeyFilteredAndProjectWideEnvReads(t *testing.T) {
	st, ctx := newStore(t), context.Background()
	f := testutil.Seed(t, st, store.TypeApp)
	other := testutil.Seed(t, st, store.TypeApp)
	gone, err := st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "gone", ServiceType: store.TypeRedis, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range []struct{ id, k, v string }{
		{f.ServiceID, "A", "enc:v1:a"}, {f.ServiceID, "B", "enc:v1:b"},
		{gone.ID, "G", "enc:v1:g"}, {other.ServiceID, "O", "enc:v1:o"},
	} {
		if _, err := st.UpsertEnvVar(ctx, kv.id, kv.k, kv.v); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SoftDeleteService(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"X", "Y"} {
		if _, err := st.SetProjectVar(ctx, f.ProjectID, k, "enc:v1:"+k); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := st.EnvMapKeys(ctx, f.ServiceID, []string{"B", "NOPE"}); err != nil || len(m) != 1 || m["B"] != "enc:v1:b" {
		t.Fatalf("EnvMapKeys %v %v", m, err)
	}
	if m, err := st.EnvMapKeys(ctx, f.ServiceID, nil); err != nil || len(m) != 0 {
		t.Fatalf("EnvMapKeys(nil) %v %v", m, err)
	}
	if m, err := st.ProjectVarMapKeys(ctx, f.ProjectID, []string{"Y"}); err != nil || len(m) != 1 || m["Y"] != "enc:v1:Y" {
		t.Fatalf("ProjectVarMapKeys %v %v", m, err)
	}
	if m, err := st.ProjectVarMapKeys(ctx, other.ProjectID, []string{"Y"}); err != nil || len(m) != 0 {
		t.Fatalf("ProjectVarMapKeys other project %v %v", m, err)
	}
	keys, err := st.ProjectEnvKeys(ctx, f.ProjectID)
	if err != nil || len(keys) != 1 || strings.Join(keys[f.ServiceID], ",") != "A,B" {
		t.Fatalf("ProjectEnvKeys %v %v", keys, err)
	}
	vals := map[string]string{}
	complete, err := st.ScanProjectEnvValues(ctx, f.ProjectID, "", 100, 1<<20, func(id, k, v string) bool {
		vals[id+"/"+k] = v
		return true
	})
	if err != nil || !complete || len(vals) != 2 || vals[f.ServiceID+"/A"] != "enc:v1:a" {
		t.Fatalf("ScanProjectEnvValues %v %v %v", vals, complete, err)
	}
	// exceptID drops that service; false skips the rest of a service.
	seen := 0
	if complete, err := st.ScanProjectEnvValues(ctx, f.ProjectID, f.ServiceID, 100, 1<<20, func(string, string, string) bool { seen++; return true }); err != nil || !complete || seen != 0 {
		t.Fatalf("exceptID: %d %v %v", seen, complete, err)
	}
	if complete, err := st.ScanProjectEnvValues(ctx, f.ProjectID, "", 100, 1<<20, func(string, string, string) bool { seen++; return false }); err != nil || !complete || seen != 1 {
		t.Fatalf("skip: %d %v %v", seen, complete, err)
	}
	// Caps: rows, then bytes (each row counts, skipped ones too).
	if complete, err := st.ScanProjectEnvValues(ctx, f.ProjectID, "", 1, 1<<20, func(string, string, string) bool { return false }); err != nil || complete {
		t.Fatalf("row cap: %v %v", complete, err)
	}
	if complete, err := st.ScanProjectEnvValues(ctx, f.ProjectID, "", 100, len("enc:v1:a")+1, func(string, string, string) bool { return true }); err != nil || complete {
		t.Fatalf("byte cap: %v %v", complete, err)
	}
}
