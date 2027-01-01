// Package workflows holds the Temporal workflows that build and run
// deployments, their activities, and the starter used by the outbox.
package workflows

import (
	"infrapilot/internal/published"
	"infrapilot/internal/store"
)

const TaskQueue = "deployments"

func DeployWorkflowID(deploymentID string) string { return "deploy-" + deploymentID }
func ContainerName(deploymentID string) string    { return "cp-" + deploymentID }
func ServiceAlias(serviceID string) string        { return "svc-" + serviceID }
func NetworkName(projectID string) string         { return "cp-proj-" + projectID }
func VolumeName(serviceID string) string          { return "cp-vol-" + serviceID }

// PrivateDomain is a service's name on its project network (P2-1 ruling:
// "<slug>.internal"; P2-3: a network alias of every deployment), or "" without
// a slug. The published variables (P2-5) use the same host.
func PrivateDomain(slug string) string { return published.PrivateDomain(slug) }

// DetectWorkflowID is the workflow of one detect run (Plan 4 Task 11).
func DetectWorkflowID(runID string) string { return "detect-" + runID }

// PreDeployContainerName is the one-shot pre-deploy container of a
// deployment (Plan 4 Task 10). It carries the cp.serviceId label, so a
// teardown's RemoveServiceContainers removes a leftover too.
func PreDeployContainerName(deploymentID string) string { return "cp-pre-" + deploymentID }

// TenantCaps are added back (after --cap-drop ALL) for every non-managed
// service. Node parity: stock nginx, su-exec and gosu entrypoints; blanket
// grant in Plan 1, Plan 2 replaces it with a per-service setting.
var TenantCaps = []string{"CHOWN", "SETUID", "SETGID"}

// ManagedImage describes a managed database service.
type ManagedImage struct {
	Image       string
	Port        int
	PasswordEnv string            // env var holding the generated password
	Env         map[string]string // defaults; user env vars override them
	Cmd         []string
	DataDir     string   // where the image keeps its data; the named volume mounts here
	Tmpfs       []string // image-declared VOLUME paths we do not persist (no anonymous volumes)
	CapAdd      []string // capabilities added back after --cap-drop ALL, verified against the real image
	// ReadyCmd, when set, runs in the container (docker exec) after the TCP
	// probe answers, until it exits 0 (Plan 4 P2-4). It runs argv-only (no
	// shell) and must not need a secret (review SEC-1).
	ReadyCmd []string
}

var Managed = map[string]ManagedImage{
	store.TypeRedis: {
		Image: "redis:7-alpine", Port: 6379, PasswordEnv: store.RedisPasswordEnv,
		// The password is expanded inside the container, so it never appears
		// in `docker inspect` output or the host's process list.
		Cmd:     []string{"sh", "-c", `exec redis-server --dir /data --requirepass "$REDIS_PASSWORD"`},
		DataDir: "/data",
		// The command runs as root (sh, not redis-server, so the image entrypoint
		// does not drop privileges); without DAC_OVERRIDE root cannot write the
		// redis-owned volume once all capabilities are dropped.
		CapAdd: []string{"DAC_OVERRIDE"},
	},
	store.TypeMongoDB: { // #nosec G101 -- PasswordEnv is an env var name, not a credential
		Image: "mongo:7", Port: 27017, PasswordEnv: store.MongoPasswordEnv,
		Env:     map[string]string{"MONGO_INITDB_ROOT_USERNAME": "admin"},
		DataDir: "/data/db",
		Tmpfs:   []string{"/data/configdb"},
		// The entrypoint chowns the data dir and drops to mongodb with gosu;
		// DAC_READ_SEARCH lets root read journal files on an existing volume.
		CapAdd: []string{"CHOWN", "SETUID", "SETGID", "DAC_READ_SEARCH"},
	},
	// Plan 4 P2-4. The cap sets are sufficient per the real-image integration
	// test (internal/runtime/docker_managed_sql_integration_test.go); each
	// capability's necessity per the one-at-a-time removal runs in the P2-4
	// task record.
	store.TypePostgres: { // #nosec G101 -- PasswordEnv is an env var name, not a credential
		Image: "postgres:16", Port: 5432, PasswordEnv: store.PostgresPasswordEnv,
		// PGDATA is a subdirectory, so the volume root's lost+found (or any
		// other entry) never makes initdb refuse a non-empty directory.
		Env:     map[string]string{"POSTGRES_USER": "postgres", "POSTGRES_DB": "app", "PGDATA": "/var/lib/postgresql/data/pgdata"},
		DataDir: "/var/lib/postgresql/data",
		CapAdd:  postgresCaps,
		// Over TCP: the entrypoint's init server listens on the socket only, so
		// the socket would report ready before the real server starts.
		ReadyCmd: []string{"pg_isready", "-U", "postgres", "-h", "127.0.0.1"},
	},
	store.TypeMySQL: { // #nosec G101 -- PasswordEnv is an env var name, not a credential
		Image: "mysql:8.4", Port: 3306, PasswordEnv: store.MySQLPasswordEnv,
		Env:     map[string]string{"MYSQL_DATABASE": "app"},
		DataDir: "/var/lib/mysql",
		CapAdd:  mysqlCaps,
		// The init server runs with --skip-networking, so 127.0.0.1 answers
		// only once the real server is up. No password and no shell (review
		// SEC-1): mysqladmin ping exits 0 whenever the server answers, even
		// with "Access denied", and non-zero while nothing listens.
		ReadyCmd: []string{"mysqladmin", "ping", "-h", "127.0.0.1", "--silent"},
	},
}

// postgresCaps and mysqlCaps were found by removing one capability at a time
// from CHOWN, SETUID, SETGID, DAC_READ_SEARCH, FOWNER against the real
// images (first start, then a new container on the same volume; P2-4 task
// record). Postgres: the entrypoint chowns PGDATA (CHOWN) and drops to
// postgres with gosu (SETUID, SETGID); root's find in the existing data
// directory needs DAC_READ_SEARCH on the second start. MySQL: the volume
// starts as a copy of the image's mysql-owned directory, so nothing is
// chowned; gosu and mysqld's own user switch need SETUID and SETGID, and the
// entrypoint's find in /var/lib/mysql-files needs DAC_READ_SEARCH. FOWNER
// was needed by neither.
var (
	postgresCaps = []string{"CHOWN", "SETUID", "SETGID", "DAC_READ_SEARCH"}
	mysqlCaps    = []string{"SETUID", "SETGID", "DAC_READ_SEARCH"}
)
