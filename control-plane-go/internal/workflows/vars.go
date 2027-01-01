package workflows

import (
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"infrapilot/internal/gitsrc"
	"infrapilot/internal/published"
	"infrapilot/internal/store"
)

// The system variables (Plan 4 P2-2), Railway's RAILWAY_* counterparts. The
// worker sets them on the build (as build secrets and `railpack prepare`
// variables, like the owner's), the pre-deploy command and the running
// container, over any variable of the same name: the env API refuses every
// INFRAPILOT_ name (store.IsSystemVarKey), so only a Node-era row can hold
// one, and decryptedEnv drops every such row (any letter case) before the
// system variables are set. Their values are not secrets: they are never
// scrubbed from logs and are not part of the build's secrets-hash.
const (
	VarServiceID     = store.SystemVarPrefix + "SERVICE_ID"
	VarServiceName   = store.SystemVarPrefix + "SERVICE_NAME"
	VarProjectID     = store.SystemVarPrefix + "PROJECT_ID"
	VarDeploymentID  = store.SystemVarPrefix + "DEPLOYMENT_ID"
	VarGitCommitSha  = store.SystemVarPrefix + "GIT_COMMIT_SHA"
	VarGitBranch     = store.SystemVarPrefix + "GIT_BRANCH"
	VarPublicDomain  = store.SystemVarPrefix + "PUBLIC_DOMAIN"
	VarPrivateDomain = store.SystemVarPrefix + "PRIVATE_DOMAIN"
)

// commitRe is a requested ref that is a commit (as build.checkoutRef reads it).
var commitRe = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

// SystemVars are the system variables of a deployment. A variable that does
// not apply is absent, not empty:
//   - INFRAPILOT_SERVICE_ID, _PROJECT_ID, _DEPLOYMENT_ID: always;
//   - INFRAPILOT_SERVICE_NAME: the service's name (absent only for a job
//     without one), every control character turned into a space and invalid
//     UTF-8 replaced (STAFF-1: a Node-era name was never validated, and the
//     runtime refuses a value with a line break);
//   - INFRAPILOT_GIT_BRANCH and INFRAPILOT_GIT_COMMIT_SHA: services built from
//     a repository only (not managed databases, not image services). The
//     branch is the one the build used (gitBranch); the commit is the one the build checked out (job.GitCommitSha), else the
//     requested ref when it is a commit (lower-cased), else absent: a branch
//     name is not a commit;
//   - INFRAPILOT_PUBLIC_DOMAIN: publicDomain, "<serviceId>.<SERVICE_BASE_DOMAIN>"
//     without scheme or port; the caller passes "" for a managed database
//     (no route);
//   - INFRAPILOT_PRIVATE_DOMAIN: privateDomain, PrivateDomain(slug).
func SystemVars(job store.Job, publicDomain, privateDomain string) map[string]string {
	out := map[string]string{
		VarServiceID:    job.ServiceID,
		VarProjectID:    job.ProjectID,
		VarDeploymentID: job.DeploymentID,
	}
	set := func(k, v string) {
		if v != "" {
			out[k] = v
		}
	}
	set(VarServiceName, cleanValue(job.ServiceName))
	if !store.IsManaged(job.ServiceType) && job.SourceImage == nil && job.ServiceType != store.TypeImage {
		set(VarGitBranch, gitBranch(job.Branch, job.CommitSha))
		sha := job.GitCommitSha
		if sha == "" && commitRe.MatchString(job.CommitSha) {
			sha = strings.ToLower(job.CommitSha)
		}
		set(VarGitCommitSha, sha)
	}
	set(VarPublicDomain, publicDomain)
	set(VarPrivateDomain, privateDomain)
	return out
}

// gitBranch is the branch a build of ref used (STAFF-2), following
// build.checkoutRef: the configured branch when ref is empty, the branch
// itself, HEAD, the legacy "main" default (the branch tip) or a hex commit;
// else ref itself, which checkoutRef fetched as a branch. A name that is not
// a valid branch name gives "" (absent).
func gitBranch(branch, ref string) string {
	b := branch
	if ref != "" && ref != branch && ref != "HEAD" && ref != "main" && !commitRe.MatchString(ref) {
		b = ref
	}
	if gitsrc.ValidBranch(b) != nil {
		return ""
	}
	return b
}

// cleanValue makes s a valid env value: invalid UTF-8 is replaced and every
// control character (CR, LF, TAB, NUL, DEL, C1) becomes a space.
func cleanValue(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}

// publicDomainOf is the host of a runtime URL ("http://<id>.<domain>:8080"
// gives "<id>.<domain>"), or "".
func publicDomainOf(runtimeURL string) string {
	u, err := url.Parse(runtimeURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// withIdentity fills a job's name and slug from the store when the job has
// none (a history recorded before P2-2); a failed read leaves them empty.
func (a *Activities) withIdentity(ctx context.Context, job store.Job) store.Job {
	if job.ServiceName == "" || job.Slug == "" {
		fresh, err := a.Store.GetJob(ctx, job.DeploymentID)
		if err != nil {
			slog.Warn("could not read the service's name: no private domain or name variables for this deployment",
				"deploymentId", job.DeploymentID, "err", err)
			return job
		}
		job.ServiceName, job.Slug = fresh.ServiceName, fresh.Slug
	}
	return job
}

// systemVars computes the job's system variables inside an activity. A job
// from a history recorded before P2-2 has no name or slug: they are read
// again from the store (a failed read leaves them out). Managed databases
// have no route, so no public domain.
func (a *Activities) systemVars(ctx context.Context, job store.Job) map[string]string {
	job = a.withIdentity(ctx, job)
	public := ""
	if !store.IsManaged(job.ServiceType) && a.Router != nil {
		public = publicDomainOf(a.Router.RuntimeURL(job.ServiceID))
	}
	return SystemVars(job, public, PrivateDomain(job.Slug))
}

// PublishedVars are the variables a managed database publishes to the other
// services of its project (Plan 4 P2-5): DATABASE_URL and PG* for postgres,
// MYSQL_URL and MYSQL* for mysql, REDIS_URL and REDIS* for redis, MONGO_URL
// and MONGO* for mongodb, with the private domain <slug>.internal as the
// host and password percent-escaped in the URL. Computed, never stored; an
// empty map for any other type or without a slug. Without a password the URL
// and the password are absent. The P2-6 reference resolver reads them.
func PublishedVars(svc store.Service, password string) map[string]string {
	out := map[string]string{}
	for _, v := range published.Vars(svc.ServiceType, svc.Slug, password) {
		out[v.Key] = v.Value
	}
	return out
}
