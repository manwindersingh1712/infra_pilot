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
		// P2-5 STAFF-1: image settings the published variables describe.
		{TypePostgres, "POSTGRES_USER", true},
		{TypePostgres, "POSTGRES_DB", true},
		{TypePostgres, "PGDATA", true},
		{TypePostgres, "PGPORT", true},
		{TypeMySQL, "MYSQL_DATABASE", true},
		{TypeMySQL, "MYSQL_TCP_PORT", true},
		{TypeMongoDB, "MONGO_INITDB_ROOT_USERNAME", true},
		// P2-5 re-review RR-1/RR-2: whole image namespaces.
		{TypeMySQL, "MYSQL_USER", true},
		{TypeMySQL, "MYSQL_PASSWORD", true},
		{TypeMySQL, "MYSQL_ROOT_HOST", true},
		{TypeMySQL, "MYSQL_ONETIME_PASSWORD", true},
		{TypeMySQL, "mysql_user", true}, // any letter case
		{TypePostgres, "POSTGRES_INITDB_ARGS", true},
		{TypePostgres, "POSTGRES_INITDB_WALDIR", true},
		{TypePostgres, "PGHOST", true},
		{TypePostgres, "PgPassFile", true},
		{TypeMongoDB, "MONGO_INITDB_DATABASE", true},
		{TypeMongoDB, "mongo_initdb_root_username", true},
		{TypeMongoDB, "MONGO_URL", false},
		{TypeMySQL, "MYSQLX_PORT", false},
		{TypePostgres, "POSTGRESQL_X", true},
		{TypeApp, "MYSQL_USER", false},
		{TypeRedis, "MYSQL_USER", false},
		{TypeMySQL, "POSTGRES_USER", false},
		{TypePostgres, "MYSQL_DATABASE", false},
		{TypeRedis, "POSTGRES_USER", false},
		{TypeApp, "POSTGRES_USER", false},
		{TypeApp, "PGDATA", false},
		{TypeApp, "MONGO_INITDB_ROOT_USERNAME", false},
	}
	for _, c := range cases {
		if got := ReservedEnvKey(c.typ, c.key); got != c.want {
			t.Errorf("ReservedEnvKey(%s, %s) = %v, want %v", c.typ, c.key, got, c.want)
		}
	}
}

// P2-5 STAFF-1: ManagedSetupEnvKey is exactly the setup part of the reserved
// set: neither a password key nor an auth switch.
func TestManagedSetupEnvKey(t *testing.T) {
	for _, c := range []struct{ typ, key string }{
		{TypePostgres, "POSTGRES_USER"}, {TypePostgres, "POSTGRES_DB"}, {TypePostgres, "PGDATA"}, {TypePostgres, "PGPORT"},
		{TypeMySQL, "MYSQL_DATABASE"}, {TypeMySQL, "MYSQL_TCP_PORT"}, {TypeMongoDB, "MONGO_INITDB_ROOT_USERNAME"},
		{TypeMySQL, "MYSQL_PASSWORD"}, {TypeMySQL, "MYSQL_ROOT_HOST"}, {TypePostgres, "POSTGRES_INITDB_ARGS"},
		{TypeMongoDB, "MONGO_INITDB_DATABASE"},
	} {
		if !ManagedSetupEnvKey(c.typ, c.key) || ManagedPasswordKey(c.typ, c.key) || AuthDisablingEnvKey(c.typ, c.key) {
			t.Errorf("ManagedSetupEnvKey(%s, %s): want setup only", c.typ, c.key)
		}
	}
	for _, k := range []string{"POSTGRES_PASSWORD", "POSTGRES_HOST_AUTH_METHOD", "FOO"} {
		if ManagedSetupEnvKey(TypePostgres, k) {
			t.Errorf("ManagedSetupEnvKey(postgres, %s) = true", k)
		}
	}
	// The generated passwords and the auth switches keep their own checks.
	for _, c := range []struct{ typ, key string }{
		{TypeMySQL, "MYSQL_ROOT_PASSWORD"}, {TypeMySQL, "MYSQL_ALLOW_EMPTY_PASSWORD"}, {TypeMySQL, "MYSQL_RANDOM_ROOT_PASSWORD"},
		{TypeMongoDB, "MONGO_INITDB_ROOT_PASSWORD"},
	} {
		if ManagedSetupEnvKey(c.typ, c.key) {
			t.Errorf("ManagedSetupEnvKey(%s, %s) = true", c.typ, c.key)
		}
	}
}
