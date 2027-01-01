package published

import (
	"net/url"
	"strings"
	"testing"

	"infrapilot/internal/store"
)

func asMap(vs []Var) map[string]Var {
	m := map[string]Var{}
	for _, v := range vs {
		m[v.Key] = v
	}
	return m
}

func keys(vs []Var) string {
	var k []string
	for _, v := range vs {
		k = append(k, v.Key)
	}
	return strings.Join(k, ",")
}

func TestVarsPerType(t *testing.T) {
	const pw = "s3cretpw" // gitleaks:allow
	cases := []struct {
		typ, keys string
		want      map[string]string
	}{
		{store.TypePostgres, "DATABASE_URL,PGHOST,PGPORT,PGUSER,PGPASSWORD,PGDATABASE", map[string]string{
			"DATABASE_URL": "postgresql://postgres:s3cretpw@db.internal:5432/app",
			"PGHOST":       "db.internal", "PGPORT": "5432", "PGUSER": "postgres", "PGPASSWORD": pw, "PGDATABASE": "app",
		}},
		{store.TypeMySQL, "MYSQL_URL,MYSQLHOST,MYSQLPORT,MYSQLUSER,MYSQLPASSWORD,MYSQLDATABASE", map[string]string{
			"MYSQL_URL": "mysql://root:s3cretpw@db.internal:3306/app",
			"MYSQLHOST": "db.internal", "MYSQLPORT": "3306", "MYSQLUSER": "root", "MYSQLPASSWORD": pw, "MYSQLDATABASE": "app",
		}},
		{store.TypeRedis, "REDIS_URL,REDISHOST,REDISPORT,REDISUSER,REDISPASSWORD", map[string]string{
			"REDIS_URL": "redis://default:s3cretpw@db.internal:6379",
			"REDISHOST": "db.internal", "REDISPORT": "6379", "REDISUSER": "default", "REDISPASSWORD": pw,
		}},
		{store.TypeMongoDB, "MONGO_URL,MONGOHOST,MONGOPORT,MONGOUSER,MONGOPASSWORD", map[string]string{
			"MONGO_URL": "mongodb://admin:s3cretpw@db.internal:27017",
			"MONGOHOST": "db.internal", "MONGOPORT": "27017", "MONGOUSER": "admin", "MONGOPASSWORD": pw,
		}},
	}
	for _, c := range cases {
		vs := Vars(c.typ, "db", pw)
		if got := keys(vs); got != c.keys {
			t.Errorf("%s: keys %s, want %s", c.typ, got, c.keys)
		}
		m := asMap(vs)
		for k, want := range c.want {
			if m[k].Value != want {
				t.Errorf("%s %s = %q, want %q", c.typ, k, m[k].Value, want)
			}
			secret := strings.HasSuffix(k, "PASSWORD") || strings.HasSuffix(k, "_URL")
			if m[k].Secret != secret {
				t.Errorf("%s %s secret = %v", c.typ, k, m[k].Secret)
			}
		}
	}
}

func TestVarsNotManaged(t *testing.T) {
	for _, typ := range []string{store.TypeApp, store.TypeImage, store.TypeDocker, ""} {
		if vs := Vars(typ, "db", "pw"); vs != nil {
			t.Errorf("%q: %v", typ, vs)
		}
	}
	if vs := Vars(store.TypeRedis, "", "pw"); vs != nil {
		t.Errorf("no slug: %v", vs)
	}
}

// A password with URL delimiters is percent-escaped in the URL only; the
// URL parses back to the exact user, password, host and port.
func TestVarsEscapePassword(t *testing.T) {
	const pw = "p@ss:w/o?r#d% +&=;$,!*'()~" // gitleaks:allow
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL, store.TypeRedis, store.TypeMongoDB} {
		vs := Vars(typ, "my-db", pw)
		var raw string
		for _, v := range vs {
			if strings.HasSuffix(v.Key, "_URL") {
				raw = v.Value
			}
			if strings.HasSuffix(v.Key, "PASSWORD") && v.Value != pw {
				t.Errorf("%s %s = %q", typ, v.Key, v.Value)
			}
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		got, _ := u.User.Password()
		if got != pw || u.Hostname() != "my-db.internal" || u.Port() != Port(typ) {
			t.Errorf("%s: %q parses to pw %q host %q port %q", typ, raw, got, u.Hostname(), u.Port())
		}
		for _, c := range "@/?#% +" {
			if strings.ContainsRune(strings.TrimPrefix(raw[:strings.LastIndex(raw, "@")], u.Scheme+"://"), c) && c != '%' {
				t.Errorf("%s: %q leaves %q unescaped", typ, raw, c)
			}
		}
	}
}

// Masked never contains the password and keeps the URL's shape; without a
// password the URL and password variables are absent.
func TestMaskedAndNoPassword(t *testing.T) {
	m := asMap(Masked(store.TypePostgres, "db", true))
	if m["DATABASE_URL"].Value != "postgresql://postgres:"+store.MaskedValue+"@db.internal:5432/app" || m["PGPASSWORD"].Value != store.MaskedValue {
		t.Errorf("masked: %+v", m)
	}
	if m["PGHOST"].Value != "db.internal" {
		t.Errorf("masked host: %+v", m["PGHOST"])
	}
	for _, typ := range []string{store.TypePostgres, store.TypeMySQL, store.TypeRedis, store.TypeMongoDB} {
		for _, vs := range [][]Var{Vars(typ, "db", ""), Masked(typ, "db", false)} {
			for _, v := range vs {
				if v.Secret {
					t.Errorf("%s: %s present without a password", typ, v.Key)
				}
			}
			if len(vs) == 0 {
				t.Errorf("%s: no variables", typ)
			}
		}
	}
}

func TestLocalURL(t *testing.T) {
	if got := URL(store.TypeMySQL, LocalHost, 20003, "a@b"); got != "mysql://root:a%40b@127.0.0.1:20003/app" {
		t.Errorf("local mysql: %s", got)
	}
	if got := MaskedURL(store.TypeRedis, LocalHost, 20001); got != "redis://default:"+store.MaskedValue+"@127.0.0.1:20001" {
		t.Errorf("masked local: %s", got)
	}
	if got := URL(store.TypeApp, LocalHost, 1, "x"); got != "" {
		t.Errorf("app: %s", got)
	}
}
