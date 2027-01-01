package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
)

const (
	// Bad signatures per client address: 30/min, burst 10. Signed deliveries
	// are not counted: GitHub's addresses are shared with everybody's webhooks
	// (T6-1).
	webhookBadEvery = 2 * time.Second
	webhookBadBurst = 10
	webhookMaxBody  = 5 << 20
	// At most webhookSlots bodies are in memory at once (T6-2), and
	// webhookAddrSlots of one client address.
	webhookSlots     = 16
	webhookAddrSlots = 4
	webhookSlotWait  = 5 * time.Second
	webhookReadTime  = 10 * time.Second
	// webhookTimeout bounds the work after the body was read.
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
	whReposAdded        = "repos_added"
	whPong              = "pong"
	whDeployed          = "deployed"
)

var (
	signatureShape    = regexp.MustCompile(`\Asha256=[0-9a-f]{64}\z`)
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
// arrived is the same every time.
type webhookWork func(ctx context.Context, tx *store.Store, arrived time.Time) (webhookResult, error)

// webhookDelivery is a signed delivery, parsed. It does not hold the body.
type webhookDelivery struct {
	id, event      string
	installationID int64
	work           webhookWork
}

// githubWebhook is POST /webhooks/github. The signature is the only
// credential. The delivery and everything it does commit together: a failed
// delivery is not recorded and can be sent again. The body, the headers and
// the signature are never logged.
func (s *Server) githubWebhook(w http.ResponseWriter, r *http.Request) {
	d, ok := s.readWebhook(w, r)
	if !ok {
		return
	}
	// The wait for a slot and the read used up part of the server's
	// WriteTimeout.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(webhookTimeout + 5*time.Second))

	// GitHub does not send a delivery again by itself, so its hanging up
	// must not undo one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), webhookTimeout)
	defer cancel()
	var res webhookResult
	// Taken once, so a retry does not make the push newer than one that came
	// meanwhile (T6-3).
	arrived, err := s.Store.Now(ctx)
	if err == nil {
		res, err = s.applyWebhook(ctx, d, arrived)
	}
	if err != nil {
		s.Metrics.GithubWebhook(d.event, "error")
		s.Log.Error("github webhook failed", "deliveryId", d.id, "event", d.event, "requestId", requestID(r), "err", err)
		writeError(w, http.StatusInternalServerError, "internal_error")
		return
	}
	if res.accessChanged {
		s.githubTokens.Invalidate(d.installationID) // after the commit (T2-3)
	}
	label, _, _ := strings.Cut(res.outcome, ":")
	s.Metrics.GithubWebhook(d.event, label)
	s.Log.Info("github webhook", "deliveryId", d.id, "event", d.event, "outcome", res.outcome, "deployments", res.deployments)
	status := http.StatusAccepted
	if res.outcome == whDuplicateDelivery || res.outcome == whPong {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"outcome": res.outcome, "deployments": res.deployments})
}

// applyWebhook records the delivery and does its work in one transaction.
func (s *Server) applyWebhook(ctx context.Context, d webhookDelivery, arrived time.Time) (res webhookResult, err error) {
	var inst *int64
	if d.installationID != 0 {
		inst = &d.installationID
	}
	err = s.Store.InTxRetry(ctx, func(tx *store.Store) error {
		res = webhookResult{outcome: whDuplicateDelivery}
		fresh, err := tx.RecordDelivery(ctx, d.id, d.event, inst, "received")
		if err != nil || !fresh {
			return err
		}
		if res, err = d.work(ctx, tx, arrived); err != nil {
			return err
		}
		return tx.SetDeliveryOutcome(ctx, d.id, res.outcome)
	})
	return res, err
}

// readWebhook reads, authenticates and parses a delivery, or answers the
// request and returns false. Cheapest check first, and nothing before the
// signature touches the body's text or the database. It holds a body slot
// from the first byte until it returns, so no body outlives its slot.
func (s *Server) readWebhook(w http.ResponseWriter, r *http.Request) (d webhookDelivery, ok bool) {
	refuse := func(status int, event, outcome, code string) (webhookDelivery, bool) {
		s.Metrics.GithubWebhook(event, outcome)
		writeError(w, status, code)
		return webhookDelivery{}, false
	}
	signature := r.Header.Get("X-Hub-Signature-256")
	if !signatureShape.MatchString(signature) {
		return refuse(http.StatusUnauthorized, "", "invalid_signature", "invalid_signature")
	}
	// A filter, not authentication: GitHub sets these headers, so somebody
	// else's webhook, sent from the same addresses as ours, ends here.
	if r.Header.Get("X-GitHub-Hook-Installation-Target-Type") != "integration" ||
		r.Header.Get("X-GitHub-Hook-Installation-Target-ID") != strconv.FormatInt(s.GitHub.App.ID, 10) {
		return refuse(http.StatusNotFound, "", "other_hook", "not_found")
	}
	if r.ContentLength > webhookMaxBody {
		return refuse(http.StatusRequestEntityTooLarge, "", "unreadable_body", "request_too_large")
	}
	addr := requestClientKey(r, s.TrustedProxies)
	release, free := s.webhookSlots.acquire(r.Context(), addr)
	if !free {
		s.webhookBusyLog.Do(func() {
			s.Log.Warn("github webhook refused: too many deliveries are being read; GitHub does not send it again by itself")
		})
		return refuse(http.StatusServiceUnavailable, "", "busy", "webhook_busy")
	}
	defer release()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.webhookSlots.read))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			return refuse(http.StatusRequestEntityTooLarge, "", "unreadable_body", "request_too_large")
		case errors.Is(err, os.ErrDeadlineExceeded):
			return refuse(http.StatusRequestTimeout, "", "unreadable_body", "request_timeout")
		}
		return refuse(http.StatusBadRequest, "", "unreadable_body", "invalid_request")
	}
	if !github.VerifySignature(s.GitHub.WebhookSecret, body, signature) {
		s.webhookBadLog.Do(func() {
			s.Log.Warn("github webhook signature does not match: if GitHub sent it, GITHUB_WEBHOOK_SECRET differs from the App's webhook secret (logged at most once a minute)")
		})
		if ok, wait := s.webhookLimit.take(addr); !ok {
			s.Metrics.GithubWebhook("", "invalid_signature")
			writeRetryAfter(w, wait)
			return webhookDelivery{}, false
		}
		return refuse(http.StatusUnauthorized, "", "invalid_signature", "invalid_signature")
	}
	d.event, d.id = r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	if !webhookEventShape.MatchString(d.event) || !deliveryIDShape.MatchString(d.id) {
		s.Log.Warn("github webhook refused: signed, but its event or delivery header is missing or malformed")
		return refuse(http.StatusBadRequest, "", "invalid_request", "invalid_request")
	}
	if d.installationID, d.work, err = parseWebhook(d.event, body); err != nil {
		s.Log.Warn("github webhook refused: signed, but its body is not the JSON expected; the App's webhook content type must be application/json",
			"deliveryId", d.id, "event", d.event)
		return refuse(http.StatusBadRequest, d.event, "invalid_request", "invalid_request")
	}
	return d, true
}

// parseWebhook decodes a delivery into its installation (0 for none) and its
// work. The body of an event Infra Pilot does not handle is not decoded.
func parseWebhook(event string, body []byte) (installationID int64, work webhookWork, err error) {
	nothing := func(outcome string) webhookWork {
		return func(context.Context, *store.Store, time.Time) (webhookResult, error) {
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
		return p.Installation.ID, pushWork(p, branch), nil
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
		return e.Installation.ID, func(ctx context.Context, tx *store.Store, _ time.Time) (webhookResult, error) {
			return webhookResult{outcome: change[1], accessChanged: true}, tx.MarkInstallation(ctx, e.Installation.ID, change[0])
		}, nil
	case "installation_repositories":
		var e github.InstallationReposEvent
		if err := json.Unmarshal(body, &e); err != nil {
			return 0, nil, err
		}
		if e.Action == "added" { // the cached repository list is stale
			return e.Installation.ID, func(context.Context, *store.Store, time.Time) (webhookResult, error) {
				return webhookResult{outcome: whReposAdded, accessChanged: true}, nil
			}, nil
		}
		if e.Action != "removed" {
			return e.Installation.ID, nothing(whIgnoredAction), nil
		}
		ids := make([]int64, 0, len(e.RepositoriesRemoved))
		for _, r := range e.RepositoriesRemoved {
			ids = append(ids, r.ID)
		}
		return e.Installation.ID, func(ctx context.Context, tx *store.Store, _ time.Time) (webhookResult, error) {
			_, err := tx.RemoveReposFromInstallation(ctx, e.Installation.ID, ids)
			return webhookResult{outcome: whReposRemoved, accessChanged: true}, err
		}, nil
	}
	return 0, nothing(whIgnoredEvent), nil
}

// pushWork queues a deployment of the push's commit for every service the
// installation's user linked to the branch with auto-deploy on. Another
// user's or an unlinked service is never written to (CTO-4).
func pushWork(p github.PushEvent, branch string) webhookWork {
	skip := github.SkipDeploy(p.HeadCommit.Message)
	return func(ctx context.Context, tx *store.Store, arrived time.Time) (webhookResult, error) {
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
			lp := store.LastPush{Sha: p.After, Outcome: store.PushSkippedCI, At: arrived}
			if !skip {
				if lp.Outcome, lp.DeploymentID, err = queuePush(ctx, tx, t, p, arrived); err != nil {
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
func queuePush(ctx context.Context, tx *store.Store, t store.PushTarget, p github.PushEvent, arrived time.Time) (outcome string, deploymentID *string, err error) {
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
	if _, err := tx.SupersedeQueuedPush(ctx, t.ServiceID, p.After, arrived); err != nil {
		return "", nil, err
	}
	author := p.HeadCommit.Author.Username
	if author == "" {
		author = p.HeadCommit.Author.Name
	}
	d, err := tx.QueueDeployment(ctx, store.QueueInput{ServiceID: t.ServiceID, Ref: p.After,
		Event: store.EventBuildRequested, Trigger: store.TriggerPush, CommitMessage: &p.HeadCommit.Message, CommitAuthor: &author, CreatedAt: arrived})
	if err != nil {
		return "", nil, err
	}
	return store.PushQueued, &d.ID, nil
}
