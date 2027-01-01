// Package published computes the variables a managed database publishes to
// the services of its project (Plan 4 P2-5, Railway's DATABASE_URL, PGHOST,
// …): the connection URL and its parts, with the private domain
// <slug>.internal as the host. They are computed, never stored. The API's
// Connect tab (GET /services/{id}/connect) and the worker's reference
// resolver (P2-6, workflows.PublishedVars) both use this package, which has
// no dependency beyond store, so the API does not link the workflow code.
package published

import (
	"strconv"
	"strings"

	"infrapilot/internal/store"
)

// LocalHost is the host of the development URL: managed ports are published
// on 127.0.0.1 only (EXPOSE_MANAGED_PORTS), and "localhost" can resolve to
// ::1 first, where nothing listens.
const LocalHost = "127.0.0.1"

// Var is one published variable. Secret marks a value that holds the
// password (the password itself and the URL).
type Var struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Secret bool   `json:"secret"`
}

// db describes a managed database's connection. port, user and database
// agree with workflows.Managed (the image, its env defaults); a workflows
// test checks it.
type db struct {
	scheme   string
	port     int
	user     string
	database string // "" when the URL has no path
	// names of the variables: URL, host, port, user, password, database
	// ("" = not published).
	urlKey, hostKey, portKey, userKey, passKey, dbKey string
}

var dbs = map[string]db{
	store.TypePostgres: {scheme: "postgresql", port: 5432, user: "postgres", database: "app",
		urlKey: "DATABASE_URL", hostKey: "PGHOST", portKey: "PGPORT", userKey: "PGUSER", passKey: "PGPASSWORD", dbKey: "PGDATABASE"},
	store.TypeMySQL: {scheme: "mysql", port: 3306, user: "root", database: "app",
		urlKey: "MYSQL_URL", hostKey: "MYSQLHOST", portKey: "MYSQLPORT", userKey: "MYSQLUSER", passKey: "MYSQLPASSWORD", dbKey: "MYSQLDATABASE"},
	// "default", not an empty user: redis-cli 7.4 answers WRONGPASS to
	// redis://:<pw>@ (Plan 2 cutover verification).
	store.TypeRedis: {scheme: "redis", port: 6379, user: "default",
		urlKey: "REDIS_URL", hostKey: "REDISHOST", portKey: "REDISPORT", userKey: "REDISUSER", passKey: "REDISPASSWORD"},
	// No path: the root user authenticates against admin, the default
	// authSource of a URL without a database.
	store.TypeMongoDB: {scheme: "mongodb", port: 27017, user: "admin",
		urlKey: "MONGO_URL", hostKey: "MONGOHOST", portKey: "MONGOPORT", userKey: "MONGOUSER", passKey: "MONGOPASSWORD"},
}

// PrivateDomain is the private domain of a service (Plan 4 P2-3): the
// network alias <slug>.internal every container of the service gets on its
// project network. "" for an empty slug.
func PrivateDomain(slug string) string {
	if slug == "" {
		return ""
	}
	return slug + ".internal"
}

// Port is the port a managed database of serviceType listens on inside its
// network, as a decimal string; "" for any other type.
func Port(serviceType string) string {
	d, ok := dbs[serviceType]
	if !ok {
		return ""
	}
	return strconv.Itoa(d.port)
}

// PortNumber is Port as a number (0 for any other type).
func PortNumber(serviceType string) int { return dbs[serviceType].port }

// User and Database are the user and the database the URL names ("" when
// the type has none).
func User(serviceType string) string     { return dbs[serviceType].user }
func Database(serviceType string) string { return dbs[serviceType].database }

// Vars are the variables a managed database publishes, in display order
// (URL, host, port, user, password, database), with password in plain text
// (percent-escaped in the URL). Without a password (the service never
// deployed) the URL and the password are absent, not empty: no URL that
// cannot authenticate. nil for a type that publishes nothing or an empty
// slug.
func Vars(serviceType, slug, password string) []Var {
	return build(serviceType, slug, password != "", URL(serviceType, PrivateDomain(slug), dbs[serviceType].port, password), password)
}

// Masked are Vars with the password replaced by store.MaskedValue (in the
// URL too, unescaped). hasPassword says whether the service has one.
func Masked(serviceType, slug string, hasPassword bool) []Var {
	return build(serviceType, slug, hasPassword, MaskedURL(serviceType, PrivateDomain(slug), dbs[serviceType].port), store.MaskedValue)
}

func build(serviceType, slug string, hasPassword bool, rawURL, password string) []Var {
	d, ok := dbs[serviceType]
	if !ok || slug == "" {
		return nil
	}
	var out []Var
	add := func(k, v string, secret bool) {
		if k != "" {
			out = append(out, Var{Key: k, Value: v, Secret: secret})
		}
	}
	if hasPassword {
		add(d.urlKey, rawURL, true)
	}
	add(d.hostKey, PrivateDomain(slug), false)
	add(d.portKey, strconv.Itoa(d.port), false)
	add(d.userKey, d.user, false)
	if hasPassword {
		add(d.passKey, password, true)
	}
	if d.database != "" {
		add(d.dbKey, d.database, false)
	}
	return out
}

// URL is the connection URL of a managed database of serviceType at
// host:port with password percent-escaped; "" for another type.
func URL(serviceType, host string, port int, password string) string {
	return join(serviceType, host, port, EscapeUserinfo(password))
}

// MaskedURL is URL with store.MaskedValue in place of the password.
func MaskedURL(serviceType, host string, port int) string {
	return join(serviceType, host, port, store.MaskedValue)
}

func join(serviceType, host string, port int, pw string) string {
	d, ok := dbs[serviceType]
	if !ok {
		return ""
	}
	u := d.scheme + "://" + d.user + ":" + pw + "@" + host + ":" + strconv.Itoa(port)
	if d.database != "" {
		u += "/" + d.database
	}
	return u
}

// EscapeUserinfo percent-escapes every byte outside RFC 3986's unreserved
// set (letters, digits, "-._~"), so no character of a password can end the
// userinfo or change the URL's meaning, and every client library decodes it
// the same way (no "+" for a space, unlike query escaping). The worker
// scrubs a referenced database's password in this form too (P2-6 STAFF-2).
func EscapeUserinfo(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
