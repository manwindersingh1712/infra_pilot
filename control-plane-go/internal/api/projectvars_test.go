package api

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
)

type projectVarResp struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Plan 4 P2-6: shared variables. Set stores ciphertext and answers masked;
// GET is masked unless ?reveal=true (keys=… narrows), which writes an audit
// line without keys or values; DELETE is idempotent. The sentinel never
// appears in a masked response or in the log.
func TestProjectVariablesRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	hs := newHarnessWith(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&buf, nil)) })
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	base := "/projects/" + f.ProjectID + "/variables"
	const sentinel = "sk_live_SHARED_SENTINEL_77" // gitleaks:allow

	rec := hs.do("POST", base, tok, map[string]any{"key": "API_KEY", "value": sentinel})
	expectStatus(t, rec, 200)
	if strings.Contains(rec.Body.String(), sentinel) {
		t.Fatalf("set answer leaks: %s", rec.Body.String())
	}
	if v := decode[projectVarResp](t, rec); v.Key != "API_KEY" || v.Value != store.MaskedValue {
		t.Fatalf("set answer %+v", v)
	}
	expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "REGION", "value": "eu"}), 200)
	raw, err := hs.st.ProjectVarMap(context.Background(), f.ProjectID)
	if err != nil || !strings.HasPrefix(raw["API_KEY"], "enc:v1:") {
		t.Fatalf("stored %v %v", raw, err)
	}

	rec = hs.do("GET", base, tok, nil)
	expectStatus(t, rec, 200)
	if strings.Contains(rec.Body.String(), sentinel) {
		t.Fatalf("masked list leaks: %s", rec.Body.String())
	}
	list := decode[[]projectVarResp](t, rec)
	if len(list) != 2 || list[0].Key != "API_KEY" || list[0].Value != store.MaskedValue {
		t.Fatalf("list %+v", list)
	}

	rec = hs.do("GET", base+"?reveal=true&keys=API_KEY", tok, nil)
	list = decode[[]projectVarResp](t, rec)
	if list[0].Value != sentinel || list[1].Value != store.MaskedValue {
		t.Fatalf("reveal %+v", list)
	}
	out := buf.String()
	if !strings.Contains(out, "shared variables revealed") || !strings.Contains(out, "projectId="+f.ProjectID) {
		t.Fatalf("no audit line: %s", out)
	}
	for _, leak := range []string{sentinel, "API_KEY"} {
		if strings.Contains(out, leak) {
			t.Fatalf("log leaks %q: %s", leak, out)
		}
	}

	expectStatus(t, hs.do("DELETE", base+"/API_KEY", tok, nil), 200)
	expectStatus(t, hs.do("DELETE", base+"/API_KEY", tok, nil), 200) // idempotent
	if raw, _ := hs.st.ProjectVarMap(context.Background(), f.ProjectID); len(raw) != 1 {
		t.Fatalf("after delete %v", raw)
	}
}

func TestProjectVariablesValidation(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	base := "/projects/" + f.ProjectID + "/variables"
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"key": "BAD KEY", "value": "x"}, `{"error":"invalid_env_var"}`},
		{map[string]any{"key": "K", "value": "a\nb"}, `{"error":"invalid_env_var"}`},
		{map[string]any{"key": "K", "value": strings.Repeat("x", 32<<10+1)}, `{"error":"invalid_env_var"}`},
		{map[string]any{"key": "K", "value": store.MaskedValue}, `{"error":"invalid_env_var"}`},
		{map[string]any{"key": "INFRAPILOT_X", "value": "x"}, `{"error":"reserved_variable"}`},
		{map[string]any{"key": "infrapilot_x", "value": "x"}, `{"error":"reserved_variable"}`},
		{map[string]any{"key": "K"}, `{"error":"invalid_request"}`},
	} {
		rec := hs.do("POST", base, tok, c.body)
		expectStatus(t, rec, 400)
		expectBody(t, rec, c.want)
	}
	if raw, _ := hs.st.ProjectVarMap(context.Background(), f.ProjectID); len(raw) != 0 {
		t.Fatalf("stored %v", raw)
	}
}

// Another user's project (and a malformed id) answers 404 on every route,
// before anything is read or written.
func TestProjectVariablesOwnership(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	other := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(other.UserID)
	for _, p := range []string{f.ProjectID, "not-an-id"} {
		base := "/projects/" + p + "/variables"
		expectStatus(t, hs.do("GET", base, tok, nil), 404)
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": "K", "value": "v"}), 404)
		expectStatus(t, hs.do("DELETE", base+"/K", tok, nil), 404)
		expectStatus(t, hs.do("GET", "/projects/"+p+"/references", tok, nil), 404)
	}
	if raw, _ := hs.st.ProjectVarMap(context.Background(), f.ProjectID); len(raw) != 0 {
		t.Fatalf("stored %v", raw)
	}
}

type referencesResp struct {
	Services []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Slug        string `json:"slug"`
		ServiceType string `json:"serviceType"`
		Variables   []struct {
			Key    string `json:"key"`
			Source string `json:"source"`
		} `json:"variables"`
	} `json:"services"`
	Shared []string `json:"shared"`
}

// The keys a reference can name, per service (own variables, published
// variables, system variables) and the shared keys; never a value.
func TestProjectReferences(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	ctx := context.Background()
	db, err := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "db", ServiceType: store.TypePostgres})
	if err != nil {
		t.Fatal(err)
	}
	const sentinel = "ref-SENTINEL-value-88" // gitleaks:allow
	seedPassword(t, hs, db.ID, store.PostgresPasswordEnv, sentinel)
	seedPassword(t, hs, f.ServiceID, "API_TOKEN", sentinel)
	expectStatus(t, hs.do("POST", "/projects/"+f.ProjectID+"/variables", tok, map[string]any{"key": "REGION", "value": sentinel}), 200)

	rec := hs.do("GET", "/projects/"+f.ProjectID+"/references", tok, nil)
	expectStatus(t, rec, 200)
	if strings.Contains(rec.Body.String(), sentinel) {
		t.Fatalf("leaks a value: %s", rec.Body.String())
	}
	r := decode[referencesResp](t, rec)
	if len(r.Shared) != 1 || r.Shared[0] != "REGION" || len(r.Services) != 2 {
		t.Fatalf("%+v", r)
	}
	got := map[string]map[string]string{}
	for _, s := range r.Services {
		got[s.Slug] = map[string]string{}
		for _, v := range s.Variables {
			got[s.Slug][v.Key] = v.Source
		}
	}
	if got["db"]["DATABASE_URL"] != "published" || got["db"]["PGHOST"] != "published" || got["db"]["POSTGRES_PASSWORD"] != "variable" ||
		got["db"]["INFRAPILOT_PRIVATE_DOMAIN"] != "system" || got["db"]["INFRAPILOT_PUBLIC_DOMAIN"] != "" {
		t.Fatalf("db keys %v", got["db"])
	}
	if got["svc"]["API_TOKEN"] != "variable" || got["svc"]["INFRAPILOT_PUBLIC_DOMAIN"] != "system" || got["svc"]["INFRAPILOT_DEPLOYMENT_ID"] != "" {
		t.Fatalf("svc keys %v", got["svc"])
	}
}

type connectionResp struct {
	ID          string `json:"id"`
	SourceID    string `json:"sourceId"`
	TargetID    string `json:"targetId"`
	Suggestions []struct {
		ServiceID   string `json:"serviceId"`
		ServiceName string `json:"serviceName"`
		Key         string `json:"key"`
		Value       string `json:"value"`
	} `json:"suggestions"`
}

// Connecting an app to a database suggests the database's URL as a
// reference, per database type, in either direction; nothing for two apps
// or when the app already has the key.
func TestConnectionSuggestions(t *testing.T) {
	hs := newHarness(t)
	ctx := context.Background()
	for typ, key := range map[string]string{store.TypePostgres: "DATABASE_URL", store.TypeMySQL: "MYSQL_URL", store.TypeRedis: "REDIS_URL", store.TypeMongoDB: "MONGO_URL"} {
		f := testutil.Seed(t, hs.st, store.TypeApp)
		tok := hs.token(f.UserID)
		db, err := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "My DB", ServiceType: typ})
		if err != nil {
			t.Fatal(err)
		}
		rec := hs.do("POST", "/services/connections", tok, map[string]any{"sourceId": f.ServiceID, "targetId": db.ID})
		expectStatus(t, rec, 200)
		c := decode[connectionResp](t, rec)
		if c.ID == "" || c.SourceID != f.ServiceID || len(c.Suggestions) != 1 {
			t.Fatalf("%s: %+v", typ, c)
		}
		s := c.Suggestions[0]
		if s.ServiceID != f.ServiceID || s.ServiceName != "svc" || s.Key != key || s.Value != "${{my-db."+key+"}}" {
			t.Fatalf("%s: %+v", typ, s)
		}
	}
	// Reverse direction: still the app gets the suggestion.
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	db, _ := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "db", ServiceType: store.TypeRedis})
	c := decode[connectionResp](t, hs.do("POST", "/services/connections", tok, map[string]any{"sourceId": db.ID, "targetId": f.ServiceID}))
	if len(c.Suggestions) != 1 || c.Suggestions[0].ServiceID != f.ServiceID || c.Suggestions[0].Value != "${{db.REDIS_URL}}" {
		t.Fatalf("reverse: %+v", c)
	}
	// The app already has DATABASE_URL: nothing suggested.
	f = testutil.Seed(t, hs.st, store.TypeApp)
	tok = hs.token(f.UserID)
	seedPassword(t, hs, f.ServiceID, "DATABASE_URL", "mine")
	db, _ = hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "db", ServiceType: store.TypePostgres})
	rec := hs.do("POST", "/services/connections", tok, map[string]any{"sourceId": f.ServiceID, "targetId": db.ID})
	if !strings.Contains(rec.Body.String(), `"suggestions":[]`) {
		t.Fatalf("existing key: %s", rec.Body.String())
	}
	// Two apps: [].
	app2, _ := hs.st.CreateService(ctx, store.NewService{ProjectID: f.ProjectID, Name: "web", ServiceType: store.TypeApp})
	rec = hs.do("POST", "/services/connections", tok, map[string]any{"sourceId": f.ServiceID, "targetId": app2.ID})
	expectStatus(t, rec, 200)
	if !strings.Contains(rec.Body.String(), `"suggestions":[]`) {
		t.Fatalf("two apps: %s", rec.Body.String())
	}
}

// Plan 4 P2-6 PROD-2: a value made only of references holds no secret of
// its own, so it is listed as written (with reference: true); a value that
// mixes a reference with literal text stays masked.
func TestServiceEnvPureReferenceIsListed(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypeApp)
	tok := hs.token(f.UserID)
	base := "/services/" + f.ServiceID + "/env"
	rec := hs.do("POST", base, tok, map[string]any{"key": "DATABASE_URL", "value": "${{db.DATABASE_URL}}"})
	expectStatus(t, rec, 200)
	if v := decode[map[string]any](t, rec); v["value"] != "${{db.DATABASE_URL}}" || v["reference"] != true {
		t.Fatalf("set response %v", v)
	}
	for k, v := range map[string]string{"BOTH": "${{ db.PGUSER }}${{shared.X}}", "MIXED": "postgres://${{db.PGUSER}}:s3cret-literal@h", "PLAIN": "s3cret-plain"} {
		expectStatus(t, hs.do("POST", base, tok, map[string]any{"key": k, "value": v}), 200)
	}
	got := map[string]map[string]any{}
	for _, v := range decode[[]map[string]any](t, hs.do("GET", base, tok, nil)) {
		got[v["key"].(string)] = v
	}
	if got["DATABASE_URL"]["value"] != "${{db.DATABASE_URL}}" || got["DATABASE_URL"]["reference"] != true ||
		got["BOTH"]["value"] != "${{ db.PGUSER }}${{shared.X}}" || got["BOTH"]["reference"] != true ||
		got["MIXED"]["value"] != "********" || got["MIXED"]["reference"] != nil ||
		got["PLAIN"]["value"] != "********" || got["PLAIN"]["reference"] != nil {
		t.Fatalf("list %v", got)
	}
	// PROD-1: a masked value still lists the names it references (names
	// only), so the UI can flag an unknown one without revealing the value.
	if refs, _ := got["MIXED"]["references"].([]any); len(refs) != 1 || refs[0] != "db.PGUSER" || got["PLAIN"]["references"] != nil {
		t.Fatalf("references %v / %v", got["MIXED"]["references"], got["PLAIN"]["references"])
	}
	if refs, _ := got["BOTH"]["references"].([]any); len(refs) != 2 || refs[0] != "db.PGUSER" || refs[1] != "shared.X" {
		t.Fatalf("references %v", got["BOTH"]["references"])
	}
	if body := hs.do("GET", base, tok, nil).Body.String(); strings.Contains(body, "s3cret") {
		t.Fatalf("masked list leaks: %s", body)
	}
}
