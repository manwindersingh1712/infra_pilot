package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"infrapilot/internal/github"
	"infrapilot/internal/gitsrc"
	"infrapilot/internal/store"
)

// Messages of the github and autoDeploy settings (Plan 5 Task 4).
const (
	msgGithubInvalid      = "github must be null or the installationId and repoId of a repository connected through GitHub"
	msgGithubOtherRepo    = "This service builds a different repository. Change the repository URL first."
	msgGithubBranchSet    = "github.branch applies only to a service without a repository; change branch instead"
	msgBranchBesideGithub = "branch goes inside github when it is given for a service without a repository"
	msgBranchNotInRepo    = "branch does not exist in this repository"
	msgDefaultNotInRepo   = "this repository has no commits yet, or its default branch does not exist"
	msgBranchNoDefault    = "branch is needed: this repository's default branch has a name Infra Pilot cannot build"
	msgAutoDeployInvalid  = "autoDeploy must be true or false"
	msgAutoDeployNotApp   = "Switch this service to auto-detect first."
	msgAutoDeployUnlinked = "Auto-deploy needs a repository connected through GitHub."
)

// githubPatch is the github/autoDeploy part of a settings PATCH.
type githubPatch struct {
	unlink     bool // github: null
	link       *githubSource
	autoDeploy *bool // nil: not in the body
}

// takeGithub removes github and autoDeploy from patch and checks their shape.
// Errors are *settingsInvalid naming the field, never the value.
func takeGithub(patch settingsPatch, serviceType string) (githubPatch, error) {
	var out githubPatch
	for _, key := range []string{"autoDeploy", "github"} {
		raw, has := patch[key]
		if !has {
			continue
		}
		delete(patch, key)
		if !store.NeedsRepo(serviceType) {
			return out, &settingsInvalid{Field: key, Message: key + msgSourceNotRepo}
		}
		isNull := bytes.Equal(bytes.TrimSpace(raw), jsonNull)
		if key == "autoDeploy" {
			if isNull || json.Unmarshal(raw, &out.autoDeploy) != nil {
				return out, &settingsInvalid{Field: key, Message: msgAutoDeployInvalid}
			}
			if *out.autoDeploy && serviceType != store.TypeApp {
				return out, &settingsInvalid{Field: key, Message: msgAutoDeployNotApp} // a push deploys app services only
			}
			continue
		}
		if isNull {
			out.unlink = true
			continue
		}
		var body struct {
			InstallationID int64           `json:"installationId"`
			RepoID         int64           `json:"repoId"`
			Branch         json.RawMessage `json:"branch"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || body.InstallationID <= 0 || body.RepoID <= 0 {
			return out, &settingsInvalid{Field: key, Message: msgGithubInvalid}
		}
		out.link = &githubSource{InstallationID: body.InstallationID, RepoID: body.RepoID}
		if body.Branch != nil && !bytes.Equal(body.Branch, jsonNull) {
			if json.Unmarshal(body.Branch, &out.link.Branch) != nil || gitsrc.ValidBranch(out.link.Branch) != nil {
				return out, &settingsInvalid{Field: "branch", Message: msgBranchInvalid}
			}
		}
	}
	return out, nil
}

// branchProblem is where a link may name the branch: inside github, and only
// for a service that has no repository yet (Q3).
func (p githubPatch) branchProblem(repoURL *string, src sourcePatch) *settingsInvalid {
	switch {
	case p.link == nil:
		return nil
	case repoURL != nil && p.link.Branch != "":
		return &settingsInvalid{Field: "github", Message: msgGithubBranchSet}
	case repoURL == nil && src.branch != nil:
		return &settingsInvalid{Field: "branch", Message: msgBranchBesideGithub}
	}
	return nil
}

var errInstallationGone = errors.New("installation disconnected meanwhile")

// applySource stores the repoUrl, branch, github and autoDeploy of one
// settings PATCH. cur is the service, locked in tx; repo is what GitHub said
// about gh.link, read before the lock. Changing the URL to another repository
// unlinks the service.
func applySource(ctx context.Context, tx *store.Store, cur store.Service, src sourcePatch, gh githubPatch, repo github.Repo) error {
	repoURL, branch := cur.RepoURL, cur.Branch
	if src.repoURL != nil {
		repoURL = src.repoURL
	}
	if src.branch != nil {
		branch = *src.branch
	}
	repoID, instID, auto := cur.GithubRepoID, cur.GithubInstallationID, cur.AutoDeploy
	moved := repoID != nil && src.repoURL != nil && (cur.RepoURL == nil || !sameGithubRepo(*cur.RepoURL, *src.repoURL))
	if moved || gh.unlink {
		repoID, instID, auto = nil, nil, false
	}
	if gh.link != nil {
		sameID := cur.GithubRepoID != nil && *cur.GithubRepoID == repo.ID
		if inv := gh.branchProblem(repoURL, src); inv != nil {
			return inv
		}
		if repoURL == nil { // an empty service: take the repository as its source (Q3)
			repoURL, branch = &repo.HTMLURL, gh.link.Branch
			if branch == "" {
				if branch = repo.DefaultBranch; gitsrc.ValidBranch(branch) != nil {
					return &settingsInvalid{Field: "branch", Message: msgBranchNoDefault}
				}
			}
		} else if !sameGithubRepo(*repoURL, repo.HTMLURL) {
			if !sameID || src.repoURL != nil {
				return &settingsInvalid{Field: "github", Message: msgGithubOtherRepo}
			}
			repoURL = &repo.HTMLURL // renamed on GitHub (T4-2)
		}
		// Linking never starts deploys by itself (CTO-8); linking the same
		// repository again, under a new name too, changes nothing about them.
		auto = sameID && cur.AutoDeploy
		repoID, instID = &repo.ID, &gh.link.InstallationID
	}
	if src.set() || gh.link != nil {
		if err := tx.UpdateServiceSource(ctx, cur.ID, repoURL, branch); err != nil {
			return err
		}
	}
	// A push that still waits was for the old branch, repository or
	// auto-deploy setting (gate G-3).
	if branch != cur.Branch {
		if err := tx.CancelQueuedPush(ctx, cur.ID); err != nil {
			return err
		}
	}
	if !moved && !gh.unlink && gh.link == nil && gh.autoDeploy == nil {
		return nil
	}
	if instID != nil {
		switch _, err := tx.InstallationForProject(ctx, cur.ProjectID, *instID); {
		case errors.Is(err, store.ErrNotFound) && gh.link != nil:
			return errInstallationGone
		case errors.Is(err, store.ErrNotFound):
			instID = nil // left behind by a link that raced a disconnect
		case err != nil:
			return err
		}
	}
	if gh.autoDeploy != nil {
		if auto = *gh.autoDeploy; auto && instID == nil {
			return &settingsInvalid{Field: "autoDeploy", Message: msgAutoDeployUnlinked}
		}
	}
	err := tx.SetServiceGithub(ctx, cur.ID, repoID, instID, nil, auto)
	if errors.Is(err, store.ErrNotFound) { // the service is locked, so it is the installation
		return errInstallationGone
	}
	otherRepo := cur.GithubRepoID != nil && (repoID == nil || *repoID != *cur.GithubRepoID)
	if err == nil && (otherRepo || cur.AutoDeploy && !auto) {
		err = tx.CancelQueuedPush(ctx, cur.ID)
	}
	return err
}
