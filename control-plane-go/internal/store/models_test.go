package store

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTimestampMarshalsLikeJavaScriptToISOString(t *testing.T) {
	ts := Timestamp{time.Date(2026, 1, 2, 3, 4, 5, 120_000_000, time.UTC)}
	b, err := json.Marshal(ts)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `"2026-01-02T03:04:05.120Z"` {
		t.Fatalf("got %s", b)
	}
}

func TestTimestampConvertsToUTC(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	ts := Timestamp{time.Date(2026, 1, 2, 9, 0, 0, 0, ist)}
	b, _ := json.Marshal(ts)
	if string(b) != `"2026-01-02T03:30:00.000Z"` {
		t.Fatalf("got %s", b)
	}
}

func TestServiceTypeHelpers(t *testing.T) {
	if !IsManaged("redis") || !IsManaged("mongodb") || IsManaged("nodejs") {
		t.Fatal("IsManaged wrong")
	}
	for _, typ := range []string{"docker", "nodejs", "nextjs", "react"} {
		if !NeedsRepo(typ) {
			t.Fatalf("NeedsRepo(%q) = false", typ)
		}
	}
	if NeedsRepo("redis") || !ValidServiceType("nextjs") || ValidServiceType("php") {
		t.Fatal("service type helpers wrong")
	}
}

func TestServiceTypeHelpersPlan4(t *testing.T) {
	for typ, want := range map[string]struct{ managed, repo, legacy bool }{
		TypeApp:      {repo: true},
		TypeImage:    {},
		TypePostgres: {managed: true},
		TypeMySQL:    {managed: true},
		TypeRedis:    {managed: true},
		TypeMongoDB:  {managed: true},
		TypeDocker:   {repo: true, legacy: true},
		TypeNodejs:   {repo: true, legacy: true},
		TypeNextjs:   {repo: true, legacy: true},
		TypeReact:    {repo: true, legacy: true},
	} {
		if IsManaged(typ) != want.managed || NeedsRepo(typ) != want.repo || IsLegacyBuildType(typ) != want.legacy || !ValidServiceType(typ) {
			t.Errorf("%s: managed=%v repo=%v legacy=%v valid=%v", typ, IsManaged(typ), NeedsRepo(typ), IsLegacyBuildType(typ), ValidServiceType(typ))
		}
	}
	if TypeApp != "app" || TypeImage != "image" || TypePostgres != "postgres" || TypeMySQL != "mysql" {
		t.Fatal("type names changed")
	}
	for _, bad := range []string{"", "php", "APP", "postgresql"} {
		if ValidServiceType(bad) || IsLegacyBuildType(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Plan 4 P2-2: INFRAPILOT_ names are the platform's system variables. The
// refusal is case-insensitive (like prepareDenied's upper-cased compare), so
// infrapilot_service_id is refused too; the prefix alone is refused as well.
func TestIsSystemVarKey(t *testing.T) {
	for k, want := range map[string]bool{
		"INFRAPILOT_SERVICE_ID": true, "INFRAPILOT_X": true, "infrapilot_x": true, "InfraPilot_X": true,
		"INFRAPILOT_": true, "INFRAPILOT": false, "MY_INFRAPILOT_X": false, "INFRAPILOTX": false,
		"RAILWAY_PUBLIC_DOMAIN": false, "PORT": false,
	} {
		if got := IsSystemVarKey(k); got != want {
			t.Fatalf("IsSystemVarKey(%q) = %v, want %v", k, got, want)
		}
	}
}

// Plan 4 P2-4 (SEC-1): the generated password of every managed type is
// reserved for that type only.
func TestReservedEnvKeyManagedTypes(t *testing.T) {
	cases := []struct {
		typ, key string
		want     bool
	}{
		{TypeRedis, "REDIS_PASSWORD", true},
		{TypeMongoDB, "MONGO_INITDB_ROOT_PASSWORD", true},
		{TypePostgres, "POSTGRES_PASSWORD", true},
		{TypeMySQL, "MYSQL_ROOT_PASSWORD", true},
		{TypePostgres, "MYSQL_ROOT_PASSWORD", false},
		{TypeMySQL, "POSTGRES_PASSWORD", false},
		{TypeApp, "POSTGRES_PASSWORD", false},
		{TypeApp, "MYSQL_ROOT_PASSWORD", false},
		// SEC-2: switches that would turn the database's auth off.
		{TypePostgres, "POSTGRES_HOST_AUTH_METHOD", true},
		{TypeMySQL, "MYSQL_ALLOW_EMPTY_PASSWORD", true},
		{TypeMySQL, "MYSQL_RANDOM_ROOT_PASSWORD", true},
		{TypeMySQL, "POSTGRES_HOST_AUTH_METHOD", false},
		{TypePostgres, "MYSQL_ALLOW_EMPTY_PASSWORD", false},
		{TypeApp, "POSTGRES_HOST_AUTH_METHOD", false},
		{TypeApp, "MYSQL_ALLOW_EMPTY_PASSWORD", false},
	}
	for _, c := range cases {
		if got := ReservedEnvKey(c.typ, c.key); got != c.want {
			t.Errorf("ReservedEnvKey(%s, %s) = %v, want %v", c.typ, c.key, got, c.want)
		}
	}
}
