package store

import (
	"encoding/json"
	"strings"
	"time"
)

// Timestamp marshals like JavaScript's Date.toISOString(), which is how Prisma
// returned dates: millisecond precision, UTC, "Z" suffix.
type Timestamp struct{ time.Time }

func (t Timestamp) MarshalJSON() ([]byte, error) {
	return []byte(`"` + t.UTC().Format("2006-01-02T15:04:05.000Z07:00") + `"`), nil
}

const (
	StatusQueued    = "queued"
	StatusBuilding  = "building"
	StatusDeploying = "deploying"
	StatusDeployed  = "deployed"
	StatusFailed    = "failed"
)

// Deployment triggers ("Deployment"."trigger").
const (
	TriggerManual = "manual"
	TriggerPush   = "push"
)

const (
	// Legacy build types (Node era). Task 13 converts them to TypeApp.
	TypeDocker = "docker"
	TypeNodejs = "nodejs"
	TypeNextjs = "nextjs"
	TypeReact  = "react"
	// Plan 4: a repo built with its Dockerfile or Railpack, and a public image.
	TypeApp   = "app"
	TypeImage = "image"
	// Managed databases.
	TypeMongoDB  = "mongodb"
	TypeRedis    = "redis"
	TypePostgres = "postgres"
	TypeMySQL    = "mysql"
)

// IsManaged reports whether the service type runs a stock image and skips the build.
func IsManaged(serviceType string) bool {
	switch serviceType {
	case TypeMongoDB, TypeRedis, TypePostgres, TypeMySQL:
		return true
	}
	return false
}

// IsLegacyBuildType reports whether the service type is one of the Node-era
// JS/Docker types that Plan 4 Task 13 converts to TypeApp.
func IsLegacyBuildType(serviceType string) bool {
	switch serviceType {
	case TypeDocker, TypeNodejs, TypeNextjs, TypeReact:
		return true
	}
	return false
}

// IsRemovedBuildType reports whether the service type is one of the Node-era
// JS types (nodejs, nextjs, react) whose builder Plan 4 Task 13 step 5
// removed: such a service cannot deploy until it is converted to TypeApp. A
// legacy docker service still builds.
func IsRemovedBuildType(serviceType string) bool {
	switch serviceType {
	case TypeNodejs, TypeNextjs, TypeReact:
		return true
	}
	return false
}

// NeedsRepo reports whether the service type is built from a git repository.
func NeedsRepo(serviceType string) bool {
	return serviceType == TypeApp || IsLegacyBuildType(serviceType)
}

func ValidServiceType(t string) bool { return NeedsRepo(t) || IsManaged(t) || t == TypeImage }

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Password  string    `json:"-"`
	Name      *string   `json:"name"`
	CreatedAt Timestamp `json:"createdAt"`
	UpdatedAt Timestamp `json:"updatedAt"`
}

type Project struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	OwnerUserID string    `json:"ownerUserId,omitempty"` // who made it, which gives no access; not read for a guest
	CreatedAt   Timestamp `json:"createdAt,omitzero"`    // not read for a guest
	WorkspaceID string    `json:"workspaceId"`
	Role        Role      `json:"role"` // of the user it was read for
	// WorkspaceRole is that user's role in the workspace, without grants.
	WorkspaceRole Role `json:"-"`
}

type Service struct {
	ID        string `json:"id"`
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
	// Slug is Slugify(Name), or SlugCandidate(Slugify(Name), n) for a
	// backfilled duplicate, a defaulted name with a suffix, or a rename that
	// kept the slug (CTO P2-1 rulings). Unique among the project's live
	// services (migration 00006); it names the private domain <slug>.internal.
	Slug        string          `json:"slug"`
	ServiceType string          `json:"serviceType"`
	RepoURL     *string         `json:"repoUrl"`
	Branch      string          `json:"branch"`
	CreatedAt   Timestamp       `json:"createdAt"`
	PositionX   float64         `json:"positionX"`
	PositionY   float64         `json:"positionY"`
	Settings    ServiceSettings `json:"settings"`
	// Plan 5 (migration 00008). GithubRepoID set with a nil
	// GithubInstallationID: access to the repo was removed (CTO-8). The
	// stored ids only, which the API answers as its github object (T1-3): to use the installation, read ServiceGithubAccess.
	// Role is that of the user it was read for (the …For queries), ProjectRole
	// theirs on the whole project. Empty when no user was named.
	Role                 Role            `json:"role,omitempty"`
	ProjectRole          Role            `json:"-"`
	GithubRepoID         *int64          `json:"-"`
	GithubInstallationID *int64          `json:"-"`
	AutoDeploy           bool            `json:"autoDeploy"`
	LastPush             json.RawMessage `json:"lastPush"` // LastPush; nil encodes as null
}

// ServiceSettings are the per-service build and deploy settings (Railway's
// service settings). A nil pointer is "not set" (JSON null). Builder,
// RestartPolicy and RestartMaxRetries always have a value when read from the
// store (column defaults "auto", "on_failure", 10); UpdateServiceSettings
// writes those defaults for nil/empty. Image is the source image of a
// TypeImage service.
type ServiceSettings struct {
	RootDirectory      *string `json:"rootDirectory"`
	Builder            *string `json:"builder"`
	DockerfilePath     *string `json:"dockerfilePath"`
	BuildCommand       *string `json:"buildCommand"`
	StartCommand       *string `json:"startCommand"`
	PreDeployCommand   *string `json:"preDeployCommand"`
	HealthcheckPath    *string `json:"healthcheckPath"`
	HealthcheckTimeout *int    `json:"healthcheckTimeout"`
	RestartPolicy      string  `json:"restartPolicy"`
	RestartMaxRetries  *int    `json:"restartMaxRetries"`
	TargetPort         *int    `json:"targetPort"`
	Image              *string `json:"image"`
}

// ProjectVariable is a shared variable of a project (P2-1). Value is an
// enc:v1: ciphertext, or MaskedValue when listed for the owner.
type ProjectVariable struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"projectId"`
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	CreatedAt Timestamp `json:"createdAt"`
}

type EnvVar struct {
	ID        string    `json:"id"`
	ServiceID string    `json:"serviceId"`
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	CreatedAt Timestamp `json:"createdAt"`
	// RefTargets are the services, by slug, to which the value's references
	// are bound ("": none). Nil: references go by the slug.
	RefTargets map[string]string `json:"-"`
	// Reference is set by the API on a value made only of references
	// (refs.IsPure): it holds no secret, so it is listed as written (P2-6
	// PROD-2).
	Reference bool `json:"reference,omitempty"`
	// References are the "<ns>.<KEY>" names the value references, set by the
	// API's list even when the value is masked (names only; P2-6 PROD-1).
	References []string `json:"references,omitempty"`
	// TooLarge is set only by ListEnvVarsAfter: the value was over the size cap
	// and Value is empty. Not set for an oversize value that starts with enc:v1:.
	TooLarge bool `json:"-"`
	// EncryptedLarge is set only by ListEnvVarsAfter: the value was over the size
	// cap and starts with enc:v1: (ciphertext of a large plaintext). Value is
	// empty and the row was not decrypt-verified.
	EncryptedLarge bool `json:"-"`
}

type Deployment struct {
	ID        string  `json:"id"`
	ServiceID string  `json:"serviceId"`
	CommitSha string  `json:"commitSha"`
	Image     *string `json:"image"`
	Status    string  `json:"status"`
	// Role is that of the user it was read for, ServiceRole and ProjectRole
	// theirs on what it belongs to. Empty when no user was named.
	Role          Role       `json:"role,omitempty"`
	ServiceRole   Role       `json:"-"`
	ProjectRole   Role       `json:"-"`
	ContainerID   *string    `json:"containerId"`
	HostPort      *int       `json:"hostPort"`
	ContainerPort *int       `json:"containerPort"`
	RuntimeURL    *string    `json:"runtimeUrl"`
	VolumePath    *string    `json:"volumePath"`
	CreatedAt     Timestamp  `json:"createdAt"`
	UpdatedAt     Timestamp  `json:"updatedAt"`
	StoppedAt     *Timestamp `json:"stoppedAt"`
	// Builder is "dockerfile" or "railpack" once built (nil for legacy builds).
	Builder   *string         `json:"builder"`
	BuildInfo json.RawMessage `json:"buildInfo"` // nil encodes as null
	// Warnings is never nil when scanned (column default '[]'), so it encodes as [].
	Warnings []string `json:"warnings"`
	// BuiltCommitSha is the commit a repo build checked out (lower-case hex,
	// migration 00007); nil without a build or before 00007.
	BuiltCommitSha *string `json:"builtCommitSha"`
	// What the worker last saw the container do (migration 00009): "running",
	// "restarting", "exited" or "missing"; the exit code for restarting and
	// exited. nil: not observed, not a live deployment, or no worker completed
	// a round in the last 2 minutes.
	ContainerState    *string    `json:"containerState"`
	ContainerExitCode *int       `json:"containerExitCode"`
	ContainerStateAt  *Timestamp `json:"containerStateAt"`
	// Plan 5 (migration 00008): TriggerManual or TriggerPush; the commit's
	// title and author are known for a push only.
	Trigger       string  `json:"trigger"`
	CommitMessage *string `json:"commitMessage"`
	CommitAuthor  *string `json:"commitAuthor"`
	// SourceRepo is the owner/name on github.com the service was built from
	// when the deployment was queued, for the API's commitUrl (T4-5). nil for
	// any other source, and for a URL with credentials or a query.
	SourceRepo *string `json:"-"`
}

type ServiceConnection struct {
	ID        string    `json:"id"`
	SourceID  string    `json:"sourceId"`
	TargetID  string    `json:"targetId"`
	Label     *string   `json:"label"`
	CreatedAt Timestamp `json:"createdAt"`
}

// OutboxEvent is a claimed row waiting to be published.
type OutboxEvent struct {
	ID       string
	Type     string
	Payload  []byte
	Attempts int
}

// Env var names the worker generates for a managed service's password. The
// env API refuses to write or delete them (see ReservedEnvKey).
const (
	RedisPasswordEnv = "REDIS_PASSWORD"
	MongoPasswordEnv = "MONGO_INITDB_ROOT_PASSWORD" // #nosec G101 -- an env var name, not a credential
	// Plan 4 P2-4.
	PostgresPasswordEnv = "POSTGRES_PASSWORD"   // #nosec G101 -- an env var name, not a credential
	MySQLPasswordEnv    = "MYSQL_ROOT_PASSWORD" // #nosec G101 -- an env var name, not a credential
)

// ManagedPasswordEnvs lists every generated-password env var name.
var ManagedPasswordEnvs = []string{RedisPasswordEnv, MongoPasswordEnv, PostgresPasswordEnv, MySQLPasswordEnv}

// SystemVarPrefix starts the names of the system variables the worker sets
// on every build and container (Plan 4 P2-2, INFRAPILOT_SERVICE_ID, …).
const SystemVarPrefix = "INFRAPILOT_"

// IsSystemVarKey reports whether key is in the system variables' namespace:
// it starts with SystemVarPrefix in any letter case. The env API refuses
// such a key (400 reserved_variable) for every service type. The compare is
// case-insensitive (like the build's prepareDenied) so a look-alike
// infrapilot_service_id never sits next to the real one. The worker ignores
// a Node-era row in this namespace (any case) and sets the real ones.
func IsSystemVarKey(key string) bool {
	return len(key) >= len(SystemVarPrefix) && strings.EqualFold(key[:len(SystemVarPrefix)], SystemVarPrefix)
}

// ReservedEnvKey reports whether key holds the generated password of a managed
// service of the given type, is one of the image switches that would turn
// that database's authentication off (AuthDisablingEnvKey, review SEC-2), or
// is an image setting the published variables describe (ManagedSetupEnvKey,
// P2-5 STAFF-1). Non-managed services may use the same names.
func ReservedEnvKey(serviceType, key string) bool {
	return ManagedPasswordKey(serviceType, key) || AuthDisablingEnvKey(serviceType, key) ||
		ManagedSetupEnvKey(serviceType, key)
}

// ManagedSetupEnvKey reports whether key is in a managed database image's
// own configuration namespace, which could change what its published
// variables (the Connect tab, ${{db.VAR}} references) describe or harm the
// database: postgres every POSTGRES_* and PG* key (POSTGRES_USER,
// POSTGRES_DB, PGDATA, PGPORT, and POSTGRES_INITDB_ARGS, which the
// entrypoint evaluates, POSTGRES_INITDB_WALDIR, which puts the WAL outside
// the volume); mysql every MYSQL_* key (MYSQL_USER and MYSQL_PASSWORD are
// put unescaped into the entrypoint's root SQL, MYSQL_ROOT_HOST and
// MYSQL_ONETIME_PASSWORD break the published root connection); mongodb
// every MONGO_INITDB_* key. P2-5 STAFF-1, widened to whole namespaces by the
// P2-5 re-review (RR-1/RR-2). The prefix is compared in any letter case,
// like IsSystemVarKey, so a look-alike never sits next to the real name
// (the images read the upper-case names only; refusing the others costs
// nothing). The generated password (ManagedPasswordKey) and the auth
// switches (AuthDisablingEnvKey) are not included: they keep their own
// checks and messages. The API refuses to set one; the worker drops a
// Node-era row, so the image's value (workflows.Managed) holds.
func ManagedSetupEnvKey(serviceType, key string) bool {
	if ManagedPasswordKey(serviceType, key) || AuthDisablingEnvKey(serviceType, key) {
		return false
	}
	var prefixes []string
	switch serviceType {
	case TypePostgres:
		prefixes = []string{"POSTGRES", "PG"}
	case TypeMySQL:
		prefixes = []string{"MYSQL_"}
	case TypeMongoDB:
		prefixes = []string{"MONGO_INITDB_"}
	}
	for _, p := range prefixes {
		if len(key) >= len(p) && strings.EqualFold(key[:len(p)], p) {
			return true
		}
	}
	return false
}

// AuthDisablingEnvKey reports whether key is an image variable that would let
// a managed database of the given type run without a password
// (POSTGRES_HOST_AUTH_METHOD=trust, MYSQL_ALLOW_EMPTY_PASSWORD,
// MYSQL_RANDOM_ROOT_PASSWORD, which replaces the generated password). The API
// refuses to set one; the worker drops a Node-era row of that name.
func AuthDisablingEnvKey(serviceType, key string) bool {
	switch serviceType {
	case TypePostgres:
		return key == "POSTGRES_HOST_AUTH_METHOD"
	case TypeMySQL:
		return key == "MYSQL_ALLOW_EMPTY_PASSWORD" || key == "MYSQL_RANDOM_ROOT_PASSWORD"
	}
	return false
}

// ManagedPasswordKey reports whether key holds the generated password of a
// managed service of the given type.
func ManagedPasswordKey(serviceType, key string) bool {
	switch serviceType {
	case TypeRedis:
		return key == RedisPasswordEnv
	case TypeMongoDB:
		return key == MongoPasswordEnv
	case TypePostgres:
		return key == PostgresPasswordEnv
	case TypeMySQL:
		return key == MySQLPasswordEnv
	}
	return false
}
