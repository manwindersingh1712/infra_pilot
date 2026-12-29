package svcconfig

import "infrapilot/internal/store"

// Origin labels (besides a config file name).
const (
	OriginDashboard = "dashboard"
	OriginDefault   = "default"
)

// Effective is the merged settings of a service and where each one came from.
// Origin maps every settings field (its JSON name) to "dashboard", "default"
// or the config file name ("infrapilot.json", "railway.json", "railway.toml").
type Effective struct {
	Settings store.ServiceSettings `json:"settings"`
	Origin   map[string]string     `json:"origin"`
}

// Merge applies repo over dash: a value set in the repo config file wins
// (Railway semantics). The NOT NULL settings (builder, restartPolicy,
// restartMaxRetries) always get a value; nil or the column default is labelled
// "default" (Task 1 review STAFF-4), any other dashboard value "dashboard".
// The result never aliases the inputs.
func Merge(dash store.ServiceSettings, repo RepoConfig) Effective {
	m := merger{origin: map[string]string{}, source: repo.Source}
	var s store.ServiceSettings

	s.RootDirectory = m.str("rootDirectory", dash.RootDirectory, nil)
	s.DockerfilePath = m.str("dockerfilePath", dash.DockerfilePath, repo.DockerfilePath)
	s.BuildCommand = m.str("buildCommand", dash.BuildCommand, repo.BuildCommand)
	s.StartCommand = m.str("startCommand", dash.StartCommand, repo.StartCommand)
	s.PreDeployCommand = m.str("preDeployCommand", dash.PreDeployCommand, repo.PreDeployCommand)
	s.HealthcheckPath = m.str("healthcheckPath", dash.HealthcheckPath, repo.HealthcheckPath)
	s.HealthcheckTimeout = m.num("healthcheckTimeout", dash.HealthcheckTimeout, repo.HealthcheckTimeout)
	s.TargetPort = m.num("targetPort", dash.TargetPort, nil)
	s.Image = m.str("image", dash.Image, nil)

	// NOT NULL columns: treat the column default like "not set" on the
	// dashboard side, then fill the default when neither side has a value.
	builder := m.str("builder", nonDefault(dash.Builder, DefaultBuilder), repo.Builder)
	if builder == nil {
		builder = ptr(DefaultBuilder)
	}
	s.Builder = builder

	var dashPolicy *string
	if dash.RestartPolicy != "" {
		dashPolicy = ptr(dash.RestartPolicy)
	}
	policy := m.str("restartPolicy", nonDefault(dashPolicy, DefaultRestartPolicy), repo.RestartPolicy)
	if policy == nil {
		policy = ptr(DefaultRestartPolicy)
	}
	s.RestartPolicy = *policy

	retries := m.num("restartMaxRetries", nonDefault(dash.RestartMaxRetries, DefaultRestartMaxRetries), repo.RestartMaxRetries)
	if retries == nil {
		retries = ptr(DefaultRestartMaxRetries)
	}
	s.RestartMaxRetries = retries

	return Effective{Settings: s, Origin: m.origin}
}

type merger struct {
	origin map[string]string
	source string
}

func (m merger) str(field string, dash, repo *string) *string { return pick(m, field, dash, repo) }
func (m merger) num(field string, dash, repo *int) *int       { return pick(m, field, dash, repo) }

func pick[T any](m merger, field string, dash, repo *T) *T {
	switch {
	case repo != nil:
		m.origin[field] = m.source
		return ptr(*repo)
	case dash != nil:
		m.origin[field] = OriginDashboard
		return ptr(*dash)
	default:
		m.origin[field] = OriginDefault
		return nil
	}
}

// nonDefault returns nil when v is nil or equals the column default.
func nonDefault[T comparable](v *T, def T) *T {
	if v == nil || *v == def {
		return nil
	}
	return v
}

func ptr[T any](v T) *T { return &v }
