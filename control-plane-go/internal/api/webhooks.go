package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
)

const (
	// Per client address (CTO-9): 300/min, burst 100. GitHub's hook addresses
	// are shared by all installations. A bad signature costs 10.
	webhookEvery            = 200 * time.Millisecond
	webhookBurst            = 100
	webhookBadSignatureCost = 10
	webhookMaxBody          = 5 << 20
	// webhookTimeout bounds the work after the body was read, below the
	// server's 30 s WriteTimeout.
	webhookTimeout = 20 * time.Second
	// At most pushLimit push deployments per installation in pushWindow.
	pushWindow = 10 * time.Minute
	pushLimit  = 20
)

// Outcomes of a delivery, besides the store.Push ones and "deployed:<n>".
// They are stored, answered to GitHub and used as metric labels: fixed words
// only.
const (
	whDuplicateDelivery = "duplicate_delivery"
	whIgnoredEvent      = "ignored_event"
	whIgnoredRef        = "ignored_ref"
	whIgnoredAction     = "ignored_action"
	whNoService         = "no_service" // none that the installation may deploy
	whRemoved           = "installation_removed"
	whSuspended         = "installation_suspended"
	whUnsuspended       = "installation_unsuspended"
	whReposRemoved      = "repos_removed"
	whPong              = "pong"
	whDeployed          = "deployed"
)

var (
	deliveryIDShape   = regexp.MustCompile(`\A[0-9a-f-]{36}\z`)
	webhookEventShape = regexp.MustCompile(`\A[a-z_]{1,64}\z`)
	pushShaShape      = regexp.MustCompile(`\A([0-9a-f]{40}|[0-9a-f]{64})\z`)
)

// webhookResult is what a delivery did. accessChanged: the installation's
// cached token must go.
type webhookResult struct {
	outcome       string
	deployments   int
	accessChanged bool
}

// webhookWork handles a parsed delivery in its transaction. It may run more
// than once (InTxRetry), so it only writes through tx.
type webhookWork func(ctx context.Context, tx *store.Store) (webhookResult, error)

// githubWebhook is POST /webhooks/github. The signature is the only
// credential, so it is checked over the raw body before the body, or any
// other header, is looked at. The delivery and everything it does commit
// together: a failed delivery is not recorded and can be sent again. The
// body, the headers and the signature are never logged.
func (s *Server) githubWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookMaxBody))
	if err != nil {
		s.Metrics.GithubWebhook("", "unreadable_body")
		writeDecodeError(w, err, "invalid_request")
		return
	}
	if !github.VerifySignature(s.GitHub.WebhookSecret, body, r.Header.Get("X-Hub-Signature-256")) {
		// The limiter took one token already.
		s.webhookLimit.charge(requestClientKey(r, s.webhookLimit.trusted), webhookBadSignatureCost-1)
		s.Metrics.GithubWebhook("", "invalid_signature")
		writeError(w, http.StatusUnauthorized, "invalid_signature")
		return
	}
	event, deliveryID := r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	if !webhookEventShape.MatchString(event) || !deliveryIDShape.MatchString(deliveryID) {
		s.Metrics.GithubWebhook("", "invalid_request")
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	installationID, work, err := parseWebhook(event, body)
	if err != nil {
		s.Metrics.GithubWebhook(event, "invalid_request")
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}

	// GitHub does not send a delivery again by itself, so its hanging up
	// must not undo one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), webhookTimeout)
	defer cancel()
	var res webhookResult
	err = s.Store.InTxRetry(ctx, func(tx *store.Store) error {
		res = webhookResult{outcome: whDuplicateDelivery}
		var inst *int64
		if installationID != 0 {
			inst = &installationID
		}
		fresh, err := tx.RecordDelivery(ctx, deliveryID, event, inst, "received")
		if err != nil || !fresh {
			return err
		}
		if res, err = work(ctx, tx); err != nil {
			return err
		}
		return tx.SetDeliveryOutcome(ctx, deliveryID, res.outcome)
	})
	if err != nil {
		s.Metrics.GithubWebhook(event, "error")
		s.Log.Error("github webhook failed", "deliveryId", deliveryID, "event", event, "requestId", requestID(r), "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if res.accessChanged {
		s.githubTokens.Invalidate(installationID) // after the commit (T2-3)
	}
	label, _, _ := strings.Cut(res.outcome, ":")
	s.Metrics.GithubWebhook(event, label)
	s.Log.Info("github webhook", "deliveryId", deliveryID, "event", event, "outcome", res.outcome, "deployments", res.deployments)
	status := http.StatusAccepted
	if res.outcome == whDuplicateDelivery || res.outcome == whPong {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"outcome": res.outcome, "deployments": res.deployments})
}

// parseWebhook decodes a delivery into its installation (0 for none) and its
// work. The body of an event Infra Pilot does not handle is not decoded.
func parseWebhook(event string, body []byte) (installationID int64, work webhookWork, err error) {
	nothing := func(outcome string) webhookWork {
		return func(context.Context, *store.Store) (webhookResult, error) {
			return webhookResult{outcome: outcome}, nil
		}
	}
	switch event {
	case "ping":
		return 0, nothing(whPong), nil
	case "push":
		var p github.PushEvent
		if err := json.Unmarshal(body, &p); err != nil {
			return 0, nil, err
		}
		branch, ok := p.Branch()
		if !ok || p.Deleted || p.HeadCommit == nil || !pushShaShape.MatchString(p.After) || strings.Trim(p.After, "0") == "" {
			return p.Installation.ID, nothing(whIgnoredRef), nil
		}
		return p.Installation.ID, pushWork(p, branch, time.Now()), nil
	case "installation":
		var e github.InstallationEvent
		if err := json.Unmarshal(body, &e); err != nil {
			return 0, nil, err
		}
		// "created" does nothing: only the user's own callback links an
		// installation.
		change, ok := map[string][2]string{
			"deleted":   {store.InstallationRemoved, whRemoved},
			"suspend":   {store.InstallationSuspended, whSuspended},
			"unsuspend": {store.InstallationUnsuspended, whUnsuspended},
		}[e.Action]
		if !ok {
			return e.Installation.ID, nothing(whIgnoredAction), nil
		}
		return e.Installation.ID, func(ctx context.Context, tx *store.Store) (webhookResult, error) {
			return webhookResult{outcome: change[1], accessChanged: true}, tx.MarkInstallation(ctx, e.Installation.ID, change[0])
		}, nil
	case "installation_repositories":
		var e github.InstallationReposEvent
		if err := json.Unmarshal(body, &e); err != nil {
			return 0, nil, err
		}
		if e.Action != "removed" {
			return e.Installation.ID, nothing(whIgnoredAction), nil
		}
		ids := make([]int64, 0, len(e.RepositoriesRemoved))
		for _, r := range e.RepositoriesRemoved {
			ids = append(ids, r.ID)
		}
		return e.Installation.ID, func(ctx context.Context, tx *store.Store) (webhookResult, error) {
			_, err := tx.RemoveReposFromInstallation(ctx, e.Installation.ID, ids)
			return webhookResult{outcome: whReposRemoved, accessChanged: true}, err
		}, nil
	}
	return 0, nothing(whIgnoredEvent), nil
}

// pushWork queues a deployment of the push's commit for every service the
// installation's user linked to the branch with auto-deploy on. Another
// user's or an unlinked service is never written to (CTO-4).
func pushWork(p github.PushEvent, branch string, at time.Time) webhookWork {
	skip := github.SkipDeploy(p.HeadCommit.Message)
	return func(ctx context.Context, tx *store.Store) (webhookResult, error) {
		res := webhookResult{outcome: whNoService}
		if skip {
			res.outcome = store.PushSkippedCI
		}
		targets, err := tx.PushTargets(ctx, p.Repository.ID, branch) // locks the services
		if err != nil {
			return res, err
		}
		for _, t := range targets {
			if t.ServiceType != store.TypeApp || t.InstallationID == nil || *t.InstallationID != p.Installation.ID ||
				t.InstallationOwner == nil || *t.InstallationOwner != t.OwnerUserID {
				continue
			}
			lp := store.LastPush{Sha: p.After, Outcome: store.PushSkippedCI, At: at}
			if !skip {
				if lp.Outcome, lp.DeploymentID, err = queuePush(ctx, tx, t, p); err != nil {
					return res, err
				}
			}
			if err := tx.SetLastPush(ctx, t.ServiceID, lp); err != nil {
				return res, err
			}
			if lp.DeploymentID != nil {
				res.deployments++
			} else if res.outcome == whNoService {
				res.outcome = lp.Outcome // the first reason, when nothing deploys
			}
		}
		if res.deployments > 0 {
			res.outcome = fmt.Sprintf("%s:%d", whDeployed, res.deployments)
		}
		return res, nil
	}
}

// queuePush replaces the service's queued push deployments with one of this
// push, or returns why not.
func queuePush(ctx context.Context, tx *store.Store, t store.PushTarget, p github.PushEvent) (outcome string, deploymentID *string, err error) {
	if !t.AutoDeploy {
		return store.PushAutoDeployOff, nil, nil
	}
	// The replay defence: the delivery id is not signed (CTO-9).
	seen, err := tx.PushSeen(ctx, t.ServiceID, p.After)
	if err != nil {
		return "", nil, err
	}
	if seen {
		return store.PushDuplicateCommit, nil, nil
	}
	n, err := tx.RecentPushCount(ctx, p.Installation.ID, pushWindow)
	if err != nil {
		return "", nil, err
	}
	if n >= pushLimit {
		return store.PushRateLimited, nil, nil
	}
	if _, err := tx.SupersedeQueuedPush(ctx, t.ServiceID, p.After); err != nil {
		return "", nil, err
	}
	author := p.HeadCommit.Author.Username
	if author == "" {
		author = p.HeadCommit.Author.Name
	}
	d, err := tx.QueueDeployment(ctx, store.QueueInput{ServiceID: t.ServiceID, Ref: p.After,
		Event: store.EventBuildRequested, Trigger: store.TriggerPush, CommitMessage: &p.HeadCommit.Message, CommitAuthor: &author})
	if err != nil {
		return "", nil, err
	}
	return store.PushQueued, &d.ID, nil
}
