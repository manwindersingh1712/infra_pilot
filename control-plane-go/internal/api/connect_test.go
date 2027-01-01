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

type connectResp struct {
	ServiceType string `json:"serviceType"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Database    string `json:"database"`
	HasPassword bool   `json:"hasPassword"`
	Revealed    bool   `json:"revealed"`
	Variables   []struct {
		Key    string `json:"key"`
		Value  string `json:"value"`
		Secret bool   `json:"secret"`
	} `json:"variables"`
	Local *struct {
		Host string `json:"host"`
		Port int    `json:"port"`
		URL  string `json:"url"`
	} `json:"local"`
}

func (c connectResp) v(k string) string {
	for _, x := range c.Variables {
		if x.Key == k {
			return x.Value
		}
	}
	return ""
}

// seedPassword stores the generated password the way the worker does.
func seedPassword(t *testing.T, hs *harness, serviceID, key, pw string) {
	t.Helper()
	enc, err := hs.box.Encrypt(pw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hs.st.UpsertEnvVar(context.Background(), serviceID, key, enc); err != nil {
		t.Fatal(err)
	}
}

// seedLive adds a deployed deployment with a published host port.
func seedLive(t *testing.T, hs *harness, serviceID string, hostPort *int) {
	t.Helper()
	ctx := context.Background()
	d, err := hs.st.CreateDeployment(ctx, serviceID, "latest")
	if err != nil {
		t.Fatal(err)
	}
	if err := hs.st.MarkDeployed(ctx, d.ID, store.DeployedInfo{ContainerID: "c1", HostPort: hostPort, ContainerPort: 5432}); err != nil {
		t.Fatal(err)
	}
}

// Plan 4 P2-5: masked by default, plaintext with ?reveal=true, the password
// escaped in the URL, the host the private domain.
func TestConnectMaskedAndRevealed(t *testing.T) {
	var buf bytes.Buffer
	hs := newHarnessWith(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&buf, nil)) })
	f := testutil.Seed(t, hs.st, store.TypePostgres)
	tok := hs.token(f.UserID)
	const pw = "p@ss:w/rd?#x" // gitleaks:allow
	seedPassword(t, hs, f.ServiceID, store.PostgresPasswordEnv, pw)
	base := "/services/" + f.ServiceID + "/connect"

	rec := hs.do("GET", base, tok, nil)
	expectStatus(t, rec, 200)
	if strings.Contains(rec.Body.String(), "p@ss") || strings.Contains(rec.Body.String(), "p%40ss") {
		t.Fatalf("masked response leaks the password: %s", rec.Body.String())
	}
	m := decode[connectResp](t, rec)
	if m.Host != "svc.internal" || m.Port != 5432 || m.User != "postgres" || m.Database != "app" || !m.HasPassword || m.Revealed || m.Local != nil {
		t.Fatalf("masked: %+v", m)
	}
	if m.v("DATABASE_URL") != "postgresql://postgres:"+store.MaskedValue+"@svc.internal:5432/app" || m.v("PGPASSWORD") != store.MaskedValue {
		t.Fatalf("masked vars: %+v", m.Variables)
	}
	if strings.Contains(buf.String(), "revealed") {
		t.Fatalf("a masked read logged a reveal: %s", buf.String())
	}

	rec = hs.do("GET", base+"?reveal=true", tok, nil)
	expectStatus(t, rec, 200)
	r := decode[connectResp](t, rec)
	if !r.Revealed || r.v("DATABASE_URL") != "postgresql://postgres:p%40ss%3Aw%2Frd%3F%23x@svc.internal:5432/app" || r.v("PGPASSWORD") != pw {
		t.Fatalf("revealed: %+v", r)
	}
	out := buf.String()
	for _, want := range []string{"connection revealed", "serviceId=" + f.ServiceID, "userId=" + f.UserID, "requestId=" + rec.Header().Get("X-Request-ID")} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
	for _, leak := range []string{"p@ss", "p%40ss", "PGPASSWORD", "DATABASE_URL"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q: %s", leak, out)
		}
	}
}

// Every managed type answers its own variables; without a stored password
// the URL and password are absent.
func TestConnectPerTypeAndNoPassword(t *testing.T) {
	hs := newHarness(t)
	for typ, urlKey := range map[string]string{store.TypeMySQL: "MYSQL_URL", store.TypeRedis: "REDIS_URL", store.TypeMongoDB: "MONGO_URL", store.TypePostgres: "DATABASE_URL"} {
		f := testutil.Seed(t, hs.st, typ)
		r := decode[connectResp](t, hs.do("GET", "/services/"+f.ServiceID+"/connect?reveal=true", hs.token(f.UserID), nil))
		if r.ServiceType != typ || r.HasPassword || r.v(urlKey) != "" || r.Host != "svc.internal" || len(r.Variables) == 0 {
			t.Fatalf("%s without password: %+v", typ, r)
		}
		for _, v := range r.Variables {
			if v.Secret {
				t.Fatalf("%s: secret %s without a password", typ, v.Key)
			}
		}
	}
}

// The development URL on 127.0.0.1 appears only with EXPOSE_MANAGED_PORTS and
// a live deployment that published a port.
func TestConnectLocalURL(t *testing.T) {
	port := 20002
	for _, expose := range []bool{false, true} {
		hs := newHarnessWith(t, func(d *Deps) { d.ExposeManagedPorts = expose })
		f := testutil.Seed(t, hs.st, store.TypeRedis)
		seedPassword(t, hs, f.ServiceID, store.RedisPasswordEnv, "a@b")
		seedLive(t, hs, f.ServiceID, &port)
		tok := hs.token(f.UserID)
		m := decode[connectResp](t, hs.do("GET", "/services/"+f.ServiceID+"/connect", tok, nil))
		r := decode[connectResp](t, hs.do("GET", "/services/"+f.ServiceID+"/connect?reveal=true", tok, nil))
		if !expose {
			if m.Local != nil || r.Local != nil {
				t.Fatalf("local without EXPOSE_MANAGED_PORTS: %+v", r.Local)
			}
			continue
		}
		if m.Local == nil || m.Local.Host != "127.0.0.1" || m.Local.Port != 20002 || m.Local.URL != "redis://default:"+store.MaskedValue+"@127.0.0.1:20002" {
			t.Fatalf("masked local: %+v", m.Local)
		}
		if r.Local == nil || r.Local.URL != "redis://default:a%40b@127.0.0.1:20002" {
			t.Fatalf("revealed local: %+v", r.Local)
		}
	}
}

// Another user's (or a missing) service answers 404; a service that is not a
// managed database answers 400 connect_not_applicable; no token 401.
func TestConnectOwnershipAndType(t *testing.T) {
	hs := newHarness(t)
	f := testutil.Seed(t, hs.st, store.TypePostgres)
	seedPassword(t, hs, f.ServiceID, store.PostgresPasswordEnv, "intruder-must-not-see")
	other := testutil.Seed(t, hs.st, store.TypeRedis)
	for _, q := range []string{"", "?reveal=true"} {
		rec := hs.do("GET", "/services/"+f.ServiceID+"/connect"+q, hs.token(other.UserID), nil)
		expectStatus(t, rec, 404)
		if strings.Contains(rec.Body.String(), "intruder") {
			t.Fatal("password leaked to another user")
		}
		expectStatus(t, hs.do("GET", "/services/nope/connect"+q, hs.token(f.UserID), nil), 404)
		expectStatus(t, hs.do("GET", "/services/"+f.ServiceID+"/connect"+q, "", nil), 401)
	}
	app := testutil.Seed(t, hs.st, store.TypeApp)
	rec := hs.do("GET", "/services/"+app.ServiceID+"/connect", hs.token(app.UserID), nil)
	expectStatus(t, rec, 400)
	if !strings.Contains(rec.Body.String(), "connect_not_applicable") {
		t.Fatalf("app: %s", rec.Body.String())
	}
}
