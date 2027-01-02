package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"infrapilot/internal/github"
	"infrapilot/internal/store"
	"infrapilot/internal/testutil"
	"infrapilot/internal/worker/build"
	"infrapilot/internal/workflows"
)

const (
	whSecret = "fake-webhook-secret-for-tests-0123456789" // gitleaks:allow
	shaA     = "a1b2c3d4e5f60718293a4b5c6d7e8f9001122334"
	shaB     = "b2c3d4e5f60718293a4b5c6d7e8f900112233445"
	shaC     = "c3d4e5f60718293a4b5c6d7e8f90011223344556"
	// push.json: repository 4242, installation 77, branch main, this commit.
	shaFixture = "6113728f27ae82c7b1a177c8d03f9e96e0adf246"
)

// mapped returns a fixture of internal/github/testdata with edits applied.
func mapped(t *testing.T, fixture string, edit func(m map[string]any)) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "github", "testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	if edit == nil {
		return b
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	if b, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	return b
}

// pushOf is push.json for another commit and message.
func pushOf(t *testing.T, sha, message string) []byte {
	return mapped(t, "push.json", func(m map[string]any) {
		m["after"] = sha
		c := m["head_commit"].(map[string]any)
		c["id"], c["message"] = sha, message
	})
}

func sign(body []byte) string {
	m := hmac.New(sha256.New, []byte(whSecret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

var deliveryN struct {
	sync.Mutex
	n int
}

func newDelivery() string {
	deliveryN.Lock()
	defer deliveryN.Unlock()
	deliveryN.n++
	return fmt.Sprintf("72d3162e-cc78-11e3-81ab-%012x", deliveryN.n)
}

type webhookHarness struct{ *repoHarness }

func newWebhookHarness(t *testing.T, opts ...func(*Deps)) webhookHarness {
	return webhookHarness{newRepoHarness(t, append([]func(*Deps){func(d *Deps) {
		d.GitHub.WebhookSecret = []byte(whSecret)
	}}, opts...)...)}
}

// send adds the headers GitHub names our App with.
func (g webhookHarness) send(hdr map[string]string, body []byte) *httptest.ResponseRecorder {
	return g.sendFrom("192.0.2.1:1234", hdr, body)
}

func (g webhookHarness) sendFrom(addr string, hdr map[string]string, body []byte) *httptest.ResponseRecorder {
	h := map[string]string{"X-GitHub-Hook-Installation-Target-Type": "integration", "X-GitHub-Hook-Installation-Target-ID": "1001"}
	maps.Copy(h, hdr)
	return g.doFrom(addr, "POST", "/webhooks/github", "", bytes.NewReader(body), h)
}

// badSignature is well formed, so it is checked.
var badSignature = "sha256=" + strings.Repeat("0", 64)

// deliver sends a correctly signed delivery.
func (g webhookHarness) deliver(event, id string, body []byte) *httptest.ResponseRecorder {
	return g.send(map[string]string{"X-GitHub-Event": event, "X-GitHub-Delivery": id, "X-Hub-Signature-256": sign(body)}, body)
}

func (g webhookHarness) want(rec *httptest.ResponseRecorder, status int, outcome string, deployments int) {
	g.t.Helper()
	expectStatus(g.t, rec, status)
	got := decode[map[string]any](g.t, rec)
	if len(got) != 2 || got["outcome"] != outcome || got["deployments"] != float64(deployments) {
		g.t.Fatalf("answer %s, want outcome %q, %d deployments", rec.Body, outcome, deployments)
	}
}

func (g webhookHarness) push(sha string, status int, outcome string, deployments int) {
	g.t.Helper()
	g.want(g.deliver("push", newDelivery(), pushOf(g.t, sha, "Ship "+sha[:7])), status, outcome, deployments)
}

// linked is a user whose app service deploys pushes to main of repo 4242.
func (g webhookHarness) linked() testutil.Fixture {
	g.t.Helper()
	f, _ := g.seed(store.TypeApp)
	g.setLink(f.ServiceID, true)
	return f
}

func (g webhookHarness) setLink(serviceID string, auto bool) {
	g.t.Helper()
	repo, inst := int64(4242), int64(77)
	if err := g.st.SetServiceGithub(context.Background(), serviceID, &repo, &inst, nil, auto); err != nil {
		g.t.Fatal(err)
	}
}

func (g webhookHarness) exec(q string, args ...any) {
	g.t.Helper()
	if _, err := pool.Exec(context.Background(), q, args...); err != nil {
		g.t.Fatal(err)
	}
}

func (g webhookHarness) count(q string, args ...any) int {
	g.t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		g.t.Fatal(err)
	}
	return n
}

func (g webhookHarness) deliveries() int { return g.count(`SELECT count(*) FROM "GithubDelivery"`) }

// deployments of a service, newest first.
func (g webhookHarness) deployments(serviceID string) []store.Deployment {
	g.t.Helper()
	ds, err := g.st.ListDeployments(context.Background(), serviceID)
	if err != nil {
		g.t.Fatal(err)
	}
	return ds
}

func (g webhookHarness) deployment(id string) store.Deployment {
	g.t.Helper()
	d, err := g.st.GetDeployment(context.Background(), id)
	if err != nil {
		g.t.Fatal(err)
	}
	return d
}

// lastPush is the service's lastPush; the zero value when it is null.
func (g webhookHarness) lastPush(serviceID string) store.LastPush {
	g.t.Helper()
	svc, err := g.st.GetService(context.Background(), serviceID)
	if err != nil {
		g.t.Fatal(err)
	}
	var lp store.LastPush
	if svc.LastPush != nil {
		if err := json.Unmarshal(svc.LastPush, &lp); err != nil {
			g.t.Fatal(err)
		}
	}
	return lp
}

func TestWebhookSignatureRequired(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	body := pushOf(t, shaA, "x")
	for name, sig := range map[string]string{
		"missing": "", "wrong": badSignature, "for another body": sign(pushOf(t, shaB, "x")),
		"sha1": "sha1=" + strings.Repeat("0", 40), "no prefix": strings.TrimPrefix(sign(body), "sha256="),
	} {
		t.Run(name, func(t *testing.T) {
			hdr := map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": newDelivery()}
			if sig != "" {
				hdr["X-Hub-Signature-256"] = sig
			}
			expectError(t, g.send(hdr, body), 401, "invalid_signature")
		})
	}
	// The signature comes first: neither bad headers nor bad JSON are
	// reported to a caller who did not sign.
	expectError(t, g.send(nil, []byte("{")), 401, "invalid_signature")
	if n := g.deliveries(); n != 0 || len(g.deployments(f.ServiceID)) != 0 {
		t.Fatalf("an unsigned delivery wrote %d deliveries", n)
	}
	// No database access either: it answers the same with a store that fails.
	broken := newWebhookHarness(t, func(d *Deps) { d.Store = nil })
	expectError(t, broken.send(map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": newDelivery()}, body), 401, "invalid_signature")
}

func TestWebhookWithoutSecretAcceptsNothing(t *testing.T) {
	g := newWebhookHarness(t, func(d *Deps) { d.GitHub.WebhookSecret = nil })
	body := pushOf(t, shaA, "x")
	m := hmac.New(sha256.New, nil)
	m.Write(body)
	expectError(t, g.send(map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": newDelivery(),
		"X-Hub-Signature-256": "sha256=" + hex.EncodeToString(m.Sum(nil))}, body), 401, "invalid_signature")
}

func TestWebhookOff(t *testing.T) {
	hs := newHarness(t) // GitHub off
	body := pushOf(t, shaA, "x")
	expectError(t, hs.doRaw("POST", "/webhooks/github", "", bytes.NewReader(body), map[string]string{
		"X-GitHub-Event": "push", "X-GitHub-Delivery": newDelivery(), "X-Hub-Signature-256": sign(body)}), 404, "github_not_configured")
}

func TestWebhookBodyCap(t *testing.T) {
	g := newWebhookHarness(t)
	g.linked()
	pad := func(size int) []byte {
		b := pushOf(t, shaA, "x")
		return append(b, bytes.Repeat([]byte(" "), size-len(b))...)
	}
	expectError(t, g.deliver("push", newDelivery(), pad(5<<20+1)), 413, "request_too_large")
	if g.deliveries() != 0 {
		t.Fatal("an oversize delivery was recorded")
	}
	g.want(g.deliver("push", newDelivery(), pad(5<<20)), 202, "deployed:1", 1)
}

func TestWebhookBadHeadersAndBody(t *testing.T) {
	g := newWebhookHarness(t)
	body := pushOf(t, shaA, "x")
	for name, h := range map[string][2]string{
		"no event": {"", newDelivery()}, "event charset": {"Push!", newDelivery()}, "event length": {strings.Repeat("a", 65), newDelivery()},
		"no delivery": {"push", ""}, "delivery length": {"push", newDelivery() + "0"}, "delivery charset": {"push", strings.Repeat("g", 36)},
		"delivery newline": {"push", newDelivery()[:35] + "\n"},
	} {
		t.Run(name, func(t *testing.T) { expectError(t, g.deliver(h[0], h[1], body), 400, "invalid_request") })
	}
	for _, event := range []string{"push", "installation", "installation_repositories"} {
		for _, b := range []string{"", "{", `{"installation":{"id":"x"}}`, "[]"} {
			expectError(t, g.deliver(event, newDelivery(), []byte(b)), 400, "invalid_request")
		}
	}
	if g.deliveries() != 0 {
		t.Fatal("a refused delivery was recorded")
	}
}

// Review Focus 1: a redelivery deploys nothing.
func TestWebhookDuplicateDelivery(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	id := newDelivery()
	g.want(g.deliver("push", id, pushOf(t, shaA, "x")), 202, "deployed:1", 1)
	before := g.lastPush(f.ServiceID)
	g.want(g.deliver("push", id, pushOf(t, shaA, "x")), 200, "duplicate_delivery", 0)
	g.want(g.deliver("push", id, pushOf(t, shaB, "x")), 200, "duplicate_delivery", 0)
	if ds := g.deployments(f.ServiceID); len(ds) != 1 || ds[0].Status != store.StatusQueued {
		t.Fatalf("deployments %+v", ds)
	}
	if g.lastPush(f.ServiceID).Outcome != before.Outcome || g.deliveries() != 1 {
		t.Fatal("a redelivery wrote something")
	}
	if n := g.count(`SELECT count(*) FROM "GithubDelivery" WHERE "deliveryId" = $1 AND "event" = 'push' AND "installationId" = 77 AND "outcome" = 'deployed:1'`, id); n != 1 {
		t.Fatal("the first delivery's record changed")
	}
}

func TestWebhookQueuesPushDeployment(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	id := newDelivery()
	start := time.Now()
	g.want(g.deliver("push", id, pushOf(t, shaA, "Fix login\n\nlong body")), 202, "deployed:1", 1)
	d := g.deployments(f.ServiceID)[0]
	if d.Trigger != store.TriggerPush || d.CommitSha != shaA || d.Status != store.StatusQueued ||
		d.CommitMessage == nil || *d.CommitMessage != "Fix login" || d.CommitAuthor == nil || *d.CommitAuthor != "octo-dev" {
		t.Fatalf("deployment %+v", d)
	}
	lp := g.lastPush(f.ServiceID)
	if lp.Sha != shaA || lp.Outcome != store.PushQueued || lp.DeploymentID == nil || *lp.DeploymentID != d.ID ||
		lp.At.Before(start.Add(-time.Second)) || lp.At.After(time.Now()) {
		t.Fatalf("lastPush %+v", lp)
	}
	if n := g.count(`SELECT count(*) FROM "OutboxEvent" WHERE "type" = $1 AND "payload"->>'deploymentId' = $2`, store.EventBuildRequested, d.ID); n != 1 {
		t.Fatalf("%d outbox events", n)
	}
	// The log names the delivery and its outcome, and nothing of the request.
	log := g.logs.String()
	if !strings.Contains(log, "deliveryId="+id) || !strings.Contains(log, "outcome=deployed:1") || !strings.Contains(log, "deployments=1") {
		t.Fatalf("log %s", log)
	}
	for _, s := range []string{"Fix login", "octo-dev", "hello-world", "sha256=", whSecret, f.ServiceID} {
		if strings.Contains(log, s) {
			t.Fatalf("the log holds %q: %s", s, log)
		}
	}

	// Without a GitHub account the commit's author name is used.
	g.want(g.deliver("push", newDelivery(), mapped(t, "push.json", func(m map[string]any) {
		m["head_commit"].(map[string]any)["author"] = map[string]any{"name": "Ada L", "email": "ada@example.com"}
	})), 202, "deployed:1", 1)
	if d := g.deployments(f.ServiceID)[0]; d.CommitSha != shaFixture || d.CommitAuthor == nil || *d.CommitAuthor != "Ada L" {
		t.Fatalf("deployment %+v", d)
	}
}

// CTO-9: the delivery id is not signed, so a captured body can come again
// under a new one.
func TestWebhookReplayOldCommitNewDelivery(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	g.push(shaA, 202, "deployed:1", 1)
	g.push(shaB, 202, "deployed:1", 1)
	g.push(shaA, 202, "duplicate_commit", 0)
	ds := g.deployments(f.ServiceID)
	if len(ds) != 2 || ds[0].CommitSha != shaB || ds[0].Status != store.StatusQueued {
		t.Fatalf("the replay touched the newer deployment: %+v", ds)
	}
}

// Q1's accepted edge: a force-push back to a deployed commit does not deploy,
// and lastPush says why ("this commit was already deployed by an earlier
// push; deploy it from the dashboard to roll back").
func TestForcePushRewindIsDuplicate(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	g.push(shaA, 202, "deployed:1", 1)
	g.exec(`UPDATE "Deployment" SET "status" = 'deployed'`)
	g.push(shaB, 202, "deployed:1", 1)
	g.push(shaA, 202, "duplicate_commit", 0)
	if lp := g.lastPush(f.ServiceID); lp.Sha != shaA || lp.Outcome != store.PushDuplicateCommit || lp.DeploymentID != nil {
		t.Fatalf("lastPush %+v", lp)
	}
	// The way back: a manual deployment of the same commit is not refused.
	expectStatus(t, g.do("POST", "/services/"+f.ServiceID+"/deploy", g.token(f.UserID), map[string]string{"commitSha": shaA}), 200)
}

// Review Focus 2: what must not deploy, and must not write lastPush on a
// service the installation's user does not own or that is not linked.
func TestWebhookNoDeployTable(t *testing.T) {
	type tc struct {
		fixture string
		edit    func(m map[string]any)
		setup   func(g webhookHarness, f testutil.Fixture)
		outcome string
		last    string // lastPush outcome, "" = not written
	}
	msg := func(s string) func(map[string]any) {
		return func(m map[string]any) { m["head_commit"].(map[string]any)["message"] = s }
	}
	set := func(k string, v any) func(map[string]any) { return func(m map[string]any) { m[k] = v } }
	cases := map[string]tc{
		"tag":                   {fixture: "push_tag.json", outcome: "ignored_ref"},
		"deleted branch":        {fixture: "push_delete.json", edit: set("ref", "refs/heads/main"), outcome: "ignored_ref"},
		"deleted flag":          {edit: set("deleted", true), outcome: "ignored_ref"},
		"zero after":            {edit: set("after", strings.Repeat("0", 40)), outcome: "ignored_ref"},
		"no head commit":        {edit: set("head_commit", nil), outcome: "ignored_ref"},
		"after is not a commit": {edit: set("after", "--upload-pack=x"), outcome: "ignored_ref"},
		"unbuildable branch":    {edit: set("ref", "refs/heads/-x"), outcome: "ignored_ref"},
		"other branch":          {edit: set("ref", "refs/heads/dev"), outcome: "no_service"},
		"other repository":      {edit: func(m map[string]any) { m["repository"].(map[string]any)["id"] = 1 }, outcome: "no_service"},
		"other installation":    {edit: set("installation", map[string]any{"id": 78}), outcome: "no_service"},
		"no installation":       {edit: func(m map[string]any) { delete(m, "installation") }, outcome: "no_service"},
		"auto-deploy off": {setup: func(g webhookHarness, f testutil.Fixture) { g.setLink(f.ServiceID, false) },
			outcome: "auto_deploy_off", last: store.PushAutoDeployOff},
		"deleted service": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "Service" SET "deletedAt" = now() WHERE "id" = $1`, f.ServiceID)
		}, outcome: "no_service"},
		"other user's installation": {setup: func(g webhookHarness, f testutil.Fixture) {
			other := testutil.Seed(g.t, g.st, store.TypeApp)
			g.exec(`UPDATE "GithubInstallation" SET "workspaceId" = $1`, store.PersonalWorkspaceID(other.UserID))
		}, outcome: "no_service"},
		"other user's installation, skip marker": {edit: msg("[skip ci]"), setup: func(g webhookHarness, f testutil.Fixture) {
			other := testutil.Seed(g.t, g.st, store.TypeApp)
			g.exec(`UPDATE "GithubInstallation" SET "workspaceId" = $1`, store.PersonalWorkspaceID(other.UserID))
		}, outcome: "skipped_ci"},
		"removed installation": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "GithubInstallation" SET "removedAt" = now()`)
		}, outcome: "no_service"},
		"suspended installation": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "GithubInstallation" SET "suspendedAt" = now()`)
		}, outcome: "no_service"},
		"repository id but no installation": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "Service" SET "githubInstallationId" = NULL`)
		}, outcome: "no_service"},
		"manual URL of the same repository": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "Service" SET "githubInstallationId" = NULL, "githubRepoId" = NULL, "repoUrl" = 'https://github.com/octo-dev/hello-world.git'`)
		}, outcome: "no_service"},
		"not an app": {setup: func(g webhookHarness, f testutil.Fixture) {
			g.exec(`UPDATE "Service" SET "serviceType" = 'docker'`)
		}, outcome: "no_service"},
	}
	for _, m := range []string{"[skip ci]", "[ci skip]", "[no ci]", "[skip deploy]", "[deploy skip]", "***NO_CI***"} {
		cases["marker "+m] = tc{edit: msg("docs\n\n" + m), outcome: "skipped_ci", last: store.PushSkippedCI}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			if c.setup != nil {
				c.setup(g, f)
			}
			fixture := c.fixture
			if fixture == "" {
				fixture = "push.json"
			}
			edit := c.edit
			if edit == nil {
				edit = func(map[string]any) {}
			}
			g.want(g.deliver("push", newDelivery(), mapped(t, fixture, edit)), 202, c.outcome, 0)
			if n := g.count(`SELECT count(*) FROM "Deployment"`) + g.count(`SELECT count(*) FROM "OutboxEvent"`); n != 0 {
				t.Fatalf("%d rows written", n)
			}
			if n := g.count(`SELECT count(*) FROM "GithubDelivery" WHERE "outcome" = $1`, c.outcome); n != 1 {
				t.Fatal("the delivery is not recorded with its outcome")
			}
			var got *string
			if err := pool.QueryRow(context.Background(), `SELECT "lastPush"->>'outcome' FROM "Service" WHERE "id" = $1`, f.ServiceID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if (got == nil) != (c.last == "") || got != nil && *got != c.last {
				t.Fatalf("lastPush outcome %v, want %q", got, c.last)
			}
		})
	}
}

// One push reaches every service the installation's user linked to the
// branch, and only those.
func TestWebhookDeploysOnlyTheOwnersServices(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	two, err := g.st.CreateService(context.Background(), store.NewService{ProjectID: f.ProjectID, Name: "two", ServiceType: store.TypeApp, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	g.setLink(two.ID, true)
	foreign := testutil.Seed(t, g.st, store.TypeApp)
	g.exec(`UPDATE "Service" SET "githubRepoId" = 4242, "githubInstallationId" = 77, "autoDeploy" = true WHERE "id" = $1`, foreign.ServiceID)
	rec := g.deliver("push", newDelivery(), pushOf(t, shaA, "x"))
	g.want(rec, 202, "deployed:2", 2)
	if len(g.deployments(f.ServiceID)) != 1 || len(g.deployments(two.ID)) != 1 || len(g.deployments(foreign.ServiceID)) != 0 {
		t.Fatal("wrong services deployed")
	}
	if g.lastPush(foreign.ServiceID).Outcome != "" {
		t.Fatal("lastPush written on another user's service")
	}
}

// Review Focus 5: services are matched by the repository's id.
func TestRenamedRepoPushStillMatches(t *testing.T) {
	g := newWebhookHarness(t)
	g.linked()
	g.want(g.deliver("push", newDelivery(), mapped(t, "push.json", func(m map[string]any) {
		r := m["repository"].(map[string]any)
		r["full_name"], r["clone_url"] = "new-owner/new-name", "https://github.com/new-owner/new-name.git"
	})), 202, "deployed:1", 1)
}

func TestWebhookRateLimitedPerInstallation(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	sha := func(i int) string { return fmt.Sprintf("%040x", i+1) }
	for i := range 20 {
		g.push(sha(i), 202, "deployed:1", 1)
	}
	g.push(sha(20), 202, "rate_limited", 0)
	if lp := g.lastPush(f.ServiceID); lp.Outcome != store.PushRateLimited || lp.Sha != sha(20) || lp.DeploymentID != nil {
		t.Fatalf("lastPush %+v", lp)
	}
	// The newest accepted push is not superseded by the refused one.
	if ds := g.deployments(f.ServiceID); len(ds) != 20 || ds[0].Status != store.StatusQueued {
		t.Fatalf("%d deployments, newest %s", len(ds), ds[0].Status)
	}
	g.exec(`UPDATE "Deployment" SET "createdAt" = now() - interval '11 minutes'`)
	g.push(sha(20), 202, "deployed:1", 1)
}

// T6-1: the bucket counts bad signatures only, 30 a minute per address, and
// an empty one never refuses a signed delivery: GitHub's addresses are shared
// with everybody else's webhooks.
func TestWebhookBadSignatureLimit(t *testing.T) {
	g := newWebhookHarness(t, func(d *Deps) { d.AuthBurst = 1 })
	f := g.linked()
	now := time.Now()
	g.srv.webhookLimit.now = func() time.Time { return now }
	bad := func(sig, kind, id string) int {
		return g.send(map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": newDelivery(), "X-Hub-Signature-256": sig,
			"X-GitHub-Hook-Installation-Target-Type": kind, "X-GitHub-Hook-Installation-Target-ID": id}, []byte("{}")).Code
	}
	// Somebody else's webhook, or no signature at all: refused without a charge.
	for range 50 {
		if c := bad(badSignature, "repository", "1001"); c != 404 {
			t.Fatalf("a repository's webhook: %d", c)
		}
		if c := bad(badSignature, "integration", "1002"); c != 404 {
			t.Fatalf("another App's webhook: %d", c)
		}
		if c := bad("", "integration", "1001"); c != 401 {
			t.Fatalf("no signature: %d", c)
		}
	}
	for i := range 100 {
		if c, want := bad(badSignature, "integration", "1001"), map[bool]int{true: 401, false: 429}[i < 10]; c != want {
			t.Fatalf("bad signature %d: %d, want %d", i+1, c, want)
		}
	}
	g.push(shaA, 202, "deployed:1", 1)
	if g.lastPush(f.ServiceID).Outcome != store.PushQueued {
		t.Fatal("no lastPush")
	}
	// No debt: one refill allows one more, however many were refused.
	now = now.Add(2 * time.Second)
	if c := bad(badSignature, "integration", "1001"); c != 401 {
		t.Fatalf("after one refill: %d", c)
	}
	if c := bad(badSignature, "integration", "1001"); c != 429 {
		t.Fatalf("second after one refill: %d", c)
	}
	// Login from that address still has its token.
	rec := g.doFrom("192.0.2.1:1", "POST", "/auth/login", "", strings.NewReader(`{"email":"a@b.co","password":"wrongwrong"}`), nil)
	if rec.Code == 429 {
		t.Fatal("webhooks share the login bucket")
	}
}

// Signed deliveries are not counted.
func TestWebhookSignedDeliveriesUnlimited(t *testing.T) {
	g := newWebhookHarness(t)
	now := time.Now()
	g.srv.webhookLimit.now = func() time.Time { return now }
	for i := range 150 {
		if c := g.deliver("star", newDelivery(), []byte("{}")).Code; c != 202 {
			t.Fatalf("delivery %d: %d", i+1, c)
		}
	}
}

func TestWebhookEventsWithoutWork(t *testing.T) {
	g := newWebhookHarness(t)
	g.linked()
	g.want(g.deliver("ping", newDelivery(), mapped(t, "ping.json", nil)), 200, "pong", 0)
	g.want(g.deliver("star", newDelivery(), []byte(`not json`)), 202, "ignored_event", 0)
	g.want(g.deliver("installation", newDelivery(), mapped(t, "installation_deleted.json", func(m map[string]any) { m["action"] = "created" })), 202, "ignored_action", 0)
	g.want(g.deliver("installation_repositories", newDelivery(), mapped(t, "installation_repositories_removed.json", func(m map[string]any) { m["action"] = "other" })), 202, "ignored_action", 0)
	if g.deliveries() != 4 {
		t.Fatal("not every delivery is recorded")
	}
	body := httptest.NewRecorder()
	g.metrics.Handler().ServeHTTP(body, httptest.NewRequest("GET", "/metrics", nil))
	for _, w := range []string{`{event="ping",outcome="pong"} 1`, `{event="other",outcome="ignored_event"} 1`, `{event="installation",outcome="ignored_action"} 1`} {
		if !strings.Contains(body.Body.String(), "cp_github_webhooks_total"+w) {
			t.Errorf("missing metric %s", w)
		}
	}
}

// The metric's labels are bounded: no deployment count, no unsigned text.
func TestWebhookMetricOutcomes(t *testing.T) {
	g := newWebhookHarness(t)
	g.linked()
	g.push(shaA, 202, "deployed:1", 1)
	g.send(map[string]string{"X-GitHub-Event": "evil", "X-Hub-Signature-256": badSignature}, []byte("{}"))
	rec := httptest.NewRecorder()
	g.metrics.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	for _, w := range []string{`{event="push",outcome="deployed"} 1`, `{event="unverified",outcome="invalid_signature"} 1`} {
		if !strings.Contains(rec.Body.String(), "cp_github_webhooks_total"+w) {
			t.Errorf("missing metric %s", w)
		}
	}
}

func (g webhookHarness) installation(event, fixture, action, outcome string) {
	g.t.Helper()
	g.want(g.deliver(event, newDelivery(), mapped(g.t, fixture, func(m map[string]any) { m["action"] = action })), 202, outcome, 0)
}

func TestInstallationSuspendAndUnsuspend(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	access := func() int64 {
		_, inst, err := g.st.ServiceGithubAccess(context.Background(), f.ServiceID)
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	g.installation("installation", "installation_deleted.json", "suspend", "installation_suspended")
	if access() != 0 {
		t.Fatal("a suspended installation is usable")
	}
	g.installation("installation", "installation_deleted.json", "unsuspend", "installation_unsuspended")
	if access() != 77 {
		t.Fatal("the unsuspended installation is not usable")
	}
}

// T2-3: losing access drops the API's cached installation token.
func TestWebhookInvalidatesCachedToken(t *testing.T) {
	for name, c := range map[string]struct {
		event, fixture, action, outcome string
		mints                           int
	}{
		"deleted":   {"installation", "installation_deleted.json", "deleted", "installation_removed", 2},
		"suspend":   {"installation", "installation_deleted.json", "suspend", "installation_suspended", 2},
		"removed":   {"installation_repositories", "installation_repositories_removed.json", "removed", "repos_removed", 2},
		"unsuspend": {"installation", "installation_deleted.json", "unsuspend", "installation_unsuspended", 2},
		"added":     {"installation_repositories", "installation_repositories_removed.json", "added", "repos_added", 2},
		"created":   {"installation", "installation_deleted.json", "created", "ignored_action", 1},
	} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			g.linked()
			get := func() {
				if _, err := g.srv.githubTokens.Get(context.Background(), 77); err != nil {
					t.Fatal(err)
				}
			}
			get()
			before := g.callCount()
			g.installation(c.event, c.fixture, c.action, c.outcome)
			get()
			if got := g.callCount() - before; got != c.mints-1 {
				t.Fatalf("%d new token requests, want %d", got, c.mints-1)
			}
		})
	}
}

// fakeTokens is build.TokenSource for a build that must not mint.
type fakeTokens struct {
	mu sync.Mutex
	n  int
}

func (f *fakeTokens) CloneToken(context.Context, int64, int64) (github.Token, github.Repo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return github.Token{}, github.Repo{}, fmt.Errorf("minted: %w", github.ErrUnavailable)
}
func (f *fakeTokens) Revoke(context.Context, github.Token) error { return nil }

type publicAddr struct{}

func (publicAddr) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("93.184.215.14")}, nil
}

// deploy runs DeployWorkflow for the deployment with the real store
// activities. Docker and the router are nil: using either fails the run.
func (g webhookHarness) deploy(b workflows.ImageBuilder, id string) error {
	g.t.Helper()
	var s testsuite.WorkflowTestSuite
	s.SetLogger(slog.New(slog.DiscardHandler))
	env := s.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(workflows.DeployWorkflow)
	env.RegisterActivity(&workflows.Activities{Store: g.st, Secrets: g.box, Builder: b, Log: slog.New(slog.DiscardHandler),
		Cfg: workflows.ActivityConfig{RegistryHost: "reg:5001", BuildWorkdir: g.t.TempDir()}})
	env.ExecuteWorkflow(workflows.DeployWorkflow, id)
	if !env.IsWorkflowCompleted() {
		g.t.Fatal("the workflow did not complete")
	}
	return env.GetWorkflowError()
}

// Review Focus 3.
func TestInstallationDeletedRevokesAccess(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	g.installation("installation", "installation_deleted.json", "deleted", "installation_removed")
	svc, err := g.st.GetService(context.Background(), f.ServiceID)
	if err != nil || svc.GithubInstallationID != nil || svc.GithubRepoID == nil || svc.RepoURL == nil {
		t.Fatalf("service %+v %v", svc, err)
	}
	expectStatus(t, g.do("POST", "/services/"+f.ServiceID+"/deploy", g.token(f.UserID), nil), 200)
	d := g.deployments(f.ServiceID)[0]
	r, tokens := &testutil.FakeRunner{}, &fakeTokens{}
	err = g.deploy(build.Builder{R: r, Name: "b", Memory: "1g", CPUs: 1, Log: slog.New(slog.DiscardHandler), Resolver: publicAddr{},
		CacheKeySecret: bytes.Repeat([]byte{2}, 32), SecretsHashKey: bytes.Repeat([]byte{3}, 32), Tokens: tokens}, d.ID)
	var app *temporal.ApplicationError
	if !errors.As(err, &app) || app.Type() != "GithubAccessRevoked" || !app.NonRetryable() {
		t.Fatalf("err = %v", err)
	}
	if tokens.n != 0 || len(r.Calls()) != 0 || g.deployment(d.ID).Status != store.StatusFailed {
		t.Fatalf("minted %d, commands %q, status %s", tokens.n, r.Commands(), g.deployment(d.ID).Status)
	}
	// A push that still arrives deploys nothing.
	g.push(shaA, 202, "no_service", 0)
}

func TestReposRemoved(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	kept, err := g.st.CreateService(context.Background(), store.NewService{ProjectID: f.ProjectID, Name: "kept", ServiceType: store.TypeApp, Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	repo, inst := int64(9), int64(77)
	if err := g.st.SetServiceGithub(context.Background(), kept.ID, &repo, &inst, nil, true); err != nil {
		t.Fatal(err)
	}
	g.installation("installation_repositories", "installation_repositories_removed.json", "removed", "repos_removed")
	if r, i, err := g.st.ServiceGithubAccess(context.Background(), f.ServiceID); err != nil || r != 4242 || i != 0 {
		t.Fatalf("removed repository: %d %d %v", r, i, err)
	}
	if _, i, err := g.st.ServiceGithubAccess(context.Background(), kept.ID); err != nil || i != 77 {
		t.Fatalf("kept repository: %d %v", i, err)
	}
	g.push(shaA, 202, "no_service", 0)
}

const supersededByB = "Superseded by a newer push (b2c3d4e)."

func TestWebhookQueuesAndSupersedes(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	g.push(shaC, 202, "deployed:1", 1)
	building := g.deployments(f.ServiceID)[0]
	g.exec(`UPDATE "Deployment" SET "status" = 'building' WHERE "id" = $1`, building.ID)
	g.push(shaA, 202, "deployed:1", 1)
	first := g.deployments(f.ServiceID)[0]
	g.push(shaB, 202, "deployed:1", 1)
	second := g.deployments(f.ServiceID)[0]

	first = g.deployment(first.ID)
	if first.CommitSha != shaA || first.Status != store.StatusFailed || !slices.Equal(first.Warnings, []string{supersededByB}) {
		t.Fatalf("first push %+v", first)
	}
	if second.CommitSha != shaB || second.Status != store.StatusQueued || len(second.Warnings) != 0 {
		t.Fatalf("second push %+v", second)
	}
	if b := g.deployment(building.ID); b.Status != store.StatusBuilding || len(b.Warnings) != 0 {
		t.Fatalf("building push %+v", b)
	}
	for _, id := range []string{building.ID, first.ID, second.ID} {
		if n := g.count(`SELECT count(*) FROM "OutboxEvent" WHERE "payload"->>'deploymentId' = $1`, id); n != 1 {
			t.Fatalf("%d outbox events for %s", n, id)
		}
	}

	// CTO-5: the superseded row's own event still starts its workflow, which
	// ends at the claim. A nil Builder fails the run if it is used.
	if err := g.deploy(nil, first.ID); err != nil {
		t.Fatalf("workflow of the superseded push: %v", err)
	}
	if after := g.deployment(first.ID); after.Status != store.StatusFailed || !slices.Equal(after.Warnings, first.Warnings) || !after.UpdatedAt.Equal(first.UpdatedAt.Time) {
		t.Fatalf("the workflow changed the superseded row: %+v", after)
	}
}

// builderFunc runs during the build.
type builderFunc func()

func (f builderFunc) BuildAndPush(context.Context, build.Spec) (build.BuildResult, error) {
	f()
	return build.BuildResult{}, nil
}

// Q1: a push overtaken while it builds loses at the deploy claim. It starts
// no container and does not touch the route.
func TestOlderPushBuildingLosesAtClaim(t *testing.T) {
	for name, c := range map[string]struct {
		newer   func(g webhookHarness, f testutil.Fixture)
		warning string
	}{
		"newer push": {func(g webhookHarness, _ testutil.Fixture) { g.push(shaB, 202, "deployed:1", 1) }, supersededByB},
		"newer manual deployment": {func(g webhookHarness, f testutil.Fixture) {
			expectStatus(g.t, g.do("POST", "/services/"+f.ServiceID+"/deploy", g.token(f.UserID), nil), 200)
		}, "Superseded by a newer deployment."},
	} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			g.push(shaA, 202, "deployed:1", 1)
			a := g.deployments(f.ServiceID)[0]
			built := 0
			err := g.deploy(builderFunc(func() {
				built++
				if s := g.deployment(a.ID).Status; s != store.StatusBuilding {
					t.Errorf("status while building: %s", s)
				}
				c.newer(g, f)
				b := g.deployments(f.ServiceID)[0]
				if b.ID == a.ID {
					t.Error("no newer deployment")
				}
				g.exec(`UPDATE "Deployment" SET "status" = 'deployed' WHERE "id" = $1`, b.ID)
			}), a.ID)
			if err != nil || built != 1 {
				t.Fatalf("workflow error %v after %d builds", err, built)
			}
			got := g.deployment(a.ID)
			if got.Status != store.StatusFailed || !slices.Equal(got.Warnings, []string{c.warning}) || got.Image == nil || got.ContainerID != nil {
				t.Fatalf("older push %+v", got)
			}
		})
	}
}

func TestWebhookConcurrentSameService(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	shas := []string{shaA, shaB, shaC}
	var wg sync.WaitGroup
	recs := make([]*httptest.ResponseRecorder, 24)
	for i := range recs {
		body, id := pushOf(t, shas[i%len(shas)], "x"), newDelivery()
		wg.Go(func() { recs[i] = g.deliver("push", id, body) })
	}
	wg.Wait()
	deployed := 0
	for _, r := range recs {
		expectStatus(t, r, 202)
		if strings.Contains(r.Body.String(), "deployed:1") {
			deployed++
		}
	}
	ds := g.deployments(f.ServiceID)
	if deployed != 3 || len(ds) != 3 || ds[0].Status != store.StatusQueued {
		t.Fatalf("%d deployed answers, deployments %+v", deployed, ds)
	}
	for _, sha := range shas {
		if n := g.count(`SELECT count(*) FROM "Deployment" WHERE "commitSha" = $1`, sha); n != 1 {
			t.Errorf("%s has %d deployments", sha, n)
		}
	}
}

// The same delivery sent twice at once (GitHub's retry after a slow answer).
func TestWebhookConcurrentSameDelivery(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	id, body := newDelivery(), pushOf(t, shaA, "x")
	var wg sync.WaitGroup
	codes := make([]int, 8)
	for i := range codes {
		wg.Go(func() { codes[i] = g.deliver("push", id, body).Code })
	}
	wg.Wait()
	slices.Sort(codes)
	if codes[0] != 200 || codes[6] != 200 || codes[7] != 202 || len(g.deployments(f.ServiceID)) != 1 {
		t.Fatalf("codes %v", codes)
	}
}

// failWrites makes the next n INSERTs or UPDATEs of a table that match when
// fail with an error code. A sequence counts them: it survives the rollback.
func (g webhookHarness) failWrites(n int, code, op, table, when string) (attempts func() int, stop func()) {
	g.t.Helper()
	stop = func() {
		g.exec(fmt.Sprintf(`DROP TRIGGER IF EXISTS wh_fail ON %q; DROP FUNCTION IF EXISTS wh_fail(); DROP SEQUENCE IF EXISTS wh_tries`, table))
	}
	stop()
	g.exec(fmt.Sprintf(`CREATE SEQUENCE wh_tries;
		CREATE FUNCTION wh_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		  IF nextval('wh_tries') <= %d THEN RAISE EXCEPTION 'forced' USING ERRCODE = '%s'; END IF; RETURN NEW; END $$;
		CREATE TRIGGER wh_fail BEFORE %s ON %q FOR EACH ROW WHEN (%s) EXECUTE FUNCTION wh_fail()`, n, code, op, table, when))
	g.t.Cleanup(stop)
	return func() int { return g.count(`SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM wh_tries`) }, stop
}

func (g webhookHarness) failDeployments(n int, code string) (attempts func() int, stop func()) {
	return g.failWrites(n, code, "INSERT", "Deployment", "true")
}

// A push is never lost: a deadlock or serialization failure is tried again,
// and a delivery that still fails is not recorded, so a redelivery works.
func TestWebhookRetriesDeadlock(t *testing.T) {
	for _, code := range []string{"40P01", "40001"} {
		t.Run(code, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			attempts, _ := g.failDeployments(2, code)
			g.push(shaA, 202, "deployed:1", 1)
			if n := attempts(); n != 3 || len(g.deployments(f.ServiceID)) != 1 || g.deliveries() != 1 {
				t.Fatalf("%d attempts", n)
			}
		})
	}
	for name, c := range map[string]struct {
		code     string
		attempts int
	}{"deadlock every time": {"40P01", 5}, "another error": {"22000", 1}} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			attempts, stop := g.failDeployments(1000, c.code)
			id, body := newDelivery(), pushOf(t, shaA, "secret message")
			expectError(t, g.deliver("push", id, body), 500, "internal_error")
			if n := attempts(); n != c.attempts {
				t.Fatalf("%d attempts, want %d", n, c.attempts)
			}
			if g.deliveries() != 0 || g.lastPush(f.ServiceID).Outcome != "" {
				t.Fatal("a failed delivery left something")
			}
			if log := g.logs.String(); !strings.Contains(log, "deliveryId="+id) || strings.Contains(log, "secret message") {
				t.Fatalf("log %s", log)
			}
			stop()
			g.want(g.deliver("push", id, body), 202, "deployed:1", 1)
		})
	}
}

// GitHub hanging up does not roll the delivery back: it is not sent again.
func TestWebhookSurvivesClientDisconnect(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	body := pushOf(t, shaA, "x")
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/webhooks/github", io.MultiReader(bytes.NewReader(body), readerFunc(func([]byte) (int, error) {
		cancel()
		return 0, io.EOF
	}))).WithContext(ctx)
	req.Header.Set("X-GitHub-Event", "push")
	req.Header.Set("X-GitHub-Delivery", newDelivery())
	req.Header.Set("X-Hub-Signature-256", sign(body))
	req.Header.Set("X-GitHub-Hook-Installation-Target-Type", "integration")
	req.Header.Set("X-GitHub-Hook-Installation-Target-ID", "1001")
	g.h.ServeHTTP(httptest.NewRecorder(), req)
	if len(g.deployments(f.ServiceID)) != 1 {
		t.Fatal("the push was lost")
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// T6-3: a push keeps its arrival time through a retry. A arrives, is rolled
// back by deadlocks and commits after the newer B, which must stay the
// newest.
func TestWebhookRetryKeepsArrivalOrder(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	attempts, _ := g.failWrites(4, "40P01", "INSERT", "Deployment", `NEW."commitSha" = '`+shaA+`'`)
	done := make(chan *httptest.ResponseRecorder)
	bodyA := pushOf(t, shaA, "older")
	go func() { done <- g.deliver("push", newDelivery(), bodyA) }()
	for attempts() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(5 * time.Millisecond) // createdAt has millisecond precision
	g.push(shaB, 202, "deployed:1", 1)
	if n := attempts(); n >= 5 {
		t.Fatal("A committed before B: the test proves nothing")
	}
	g.want(<-done, 202, "deployed:1", 1)
	ds := g.deployments(f.ServiceID)
	if len(ds) != 2 || ds[0].CommitSha != shaB || ds[0].Status != store.StatusQueued || len(ds[0].Warnings) != 0 || !ds[1].CreatedAt.Before(ds[0].CreatedAt.Time) {
		t.Fatalf("deployments, newest first: %+v", ds)
	}
	if lp := g.lastPush(f.ServiceID); lp.Sha != shaB || lp.DeploymentID == nil || *lp.DeploymentID != ds[0].ID || !lp.At.Equal(ds[0].CreatedAt.Time) {
		t.Fatalf("lastPush %+v, newest created %s", lp, ds[0].CreatedAt)
	}
}

// Ruling: the same commit again leaves its lastPush alone.
func TestDuplicateOfTheLastPushKeepsIt(t *testing.T) {
	g := newWebhookHarness(t)
	f := g.linked()
	g.push(shaA, 202, "deployed:1", 1)
	before := g.lastPush(f.ServiceID)
	g.push(shaA, 202, "duplicate_commit", 0)
	if after := g.lastPush(f.ServiceID); after.Outcome != store.PushQueued || after.DeploymentID == nil || *after.DeploymentID != *before.DeploymentID || !after.At.Equal(before.At) {
		t.Fatalf("lastPush %+v, was %+v", after, before)
	}
}

// T6-4: a push holding the services' locks does not fail the user's request.
func TestUserRequestsRetryDeadlock(t *testing.T) {
	for name, c := range map[string]struct {
		when         string
		method, path string
		body         func(serviceID string) any
		status       int
	}{
		"disconnect": {`NEW."githubInstallationId" IS NULL`, "DELETE", "/github/installations/77", nil, 204},
		"canvas save": {"true", "PUT", "/projects/{p}/canvas", func(id string) any {
			return map[string]any{"services": []map[string]any{{"id": id, "positionX": 1, "positionY": 2}}}
		}, 200},
		"auto-layout": {"true", "POST", "/projects/{p}/canvas/auto-layout", nil, 200},
	} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			attempts, _ := g.failWrites(2, "40P01", "UPDATE", "Service", c.when)
			var body any
			if c.body != nil {
				body = c.body(f.ServiceID)
			}
			expectStatus(t, g.do(c.method, strings.Replace(c.path, "{p}", f.ProjectID, 1), g.token(f.UserID), body), c.status)
			if n := attempts(); n != 3 {
				t.Fatalf("%d attempts", n)
			}
		})
	}
}

// I-2: what the operator sees of a wrong secret or content type, without
// anything of the request.
func TestWebhookWarnings(t *testing.T) {
	g := newWebhookHarness(t)
	form := []byte("payload=%7B%22ref%22%7D")
	expectError(t, g.deliver("push", newDelivery(), form), 400, "invalid_request")
	log := g.logs.String()
	if strings.Count(log, "level=WARN") != 1 || !strings.Contains(log, "application/json") || strings.Contains(log, "payload") {
		t.Fatalf("log %s", log)
	}
	g.logs.Reset()
	for range 20 {
		g.send(map[string]string{"X-GitHub-Event": "push", "X-GitHub-Delivery": "header-text", "X-Hub-Signature-256": badSignature}, form)
	}
	log = g.logs.String()
	if strings.Count(log, "level=WARN") != 1 || !strings.Contains(log, "GITHUB_WEBHOOK_SECRET") || strings.Contains(log, "header-text") ||
		strings.Contains(log, "payload") || strings.Contains(log, badSignature) {
		t.Fatalf("log %s", log)
	}
}

// slowServer is the API on a real connection, behind a trusted proxy so a
// test can choose the client address. open starts a request that declares a
// 5 MiB body and sends all but its last byte.
func (g webhookHarness) slowServer() (url string, open func(from string) net.Conn) {
	g.t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewHTTPServer("", g.h)
	srv.Start()
	g.t.Cleanup(srv.Close)
	return srv.URL, func(from string) net.Conn {
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			g.t.Fatal(err)
		}
		g.t.Cleanup(func() { _ = c.Close() })
		go func() {
			_, _ = fmt.Fprintf(c, "POST /webhooks/github HTTP/1.1\r\nHost: x\r\nX-Forwarded-For: %s\r\nX-Hub-Signature-256: %s\r\n"+
				"X-GitHub-Hook-Installation-Target-Type: integration\r\nX-GitHub-Hook-Installation-Target-ID: 1001\r\nContent-Length: %d\r\n\r\n", from, badSignature, 5<<20)
			_, _ = io.Copy(c, io.LimitReader(zeros{}, 5<<20-1)) // no 5 MiB of its own: the test measures the heap
		}()
		return c
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func trustLoopback(d *Deps) { d.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")} }

func heapMiB() int {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	return int(m.HeapAlloc >> 20)
}

// T6-2: 100 unfinished unsigned bodies, from one address or from 100, hold at
// most 16 bodies' memory. One address cannot keep others out.
func TestWebhookUnfinishedBodiesAreBounded(t *testing.T) {
	for name, many := range map[string]bool{"one address": false, "100 addresses": true} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t, trustLoopback)
			f := g.linked()
			before := heapMiB()
			_, open := g.slowServer()
			for i := range 100 {
				from := "198.51.100.1"
				if many {
					from = fmt.Sprintf("198.51.100.%d", i+1)
				}
				open(from)
			}
			peak := 0
			for range 20 {
				time.Sleep(50 * time.Millisecond)
				peak = max(peak, heapMiB()-before)
			}
			t.Logf("live heap +%d MiB", peak)
			if peak > 120 { // 16 x 5 MiB, and the buffers' spare room
				t.Fatalf("live heap +%d MiB", peak)
			}
			if many {
				return
			}
			start := time.Now()
			g.push(shaA, 202, "deployed:1", 1)
			if d := time.Since(start); d > 2*time.Second || len(g.deployments(f.ServiceID)) != 1 {
				t.Fatalf("the signed push took %s", d)
			}
		})
	}
}

// Every way out of reading a body gives its slot back.
func TestWebhookSlotIsReleased(t *testing.T) {
	g := newWebhookHarness(t, trustLoopback)
	g.srv.webhookSlots = newBodySlots(1, 1, 300*time.Millisecond, 300*time.Millisecond)
	slots := g.srv.webhookSlots
	used := func() int {
		slots.mu.Lock()
		defer slots.mu.Unlock()
		return slots.used + len(slots.addrs)
	}
	until := func(what string, want int) {
		t.Helper()
		for range 400 {
			if used() == want {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s: slots %d, want %d", what, used(), want)
	}
	hdr := map[string]string{"X-Hub-Signature-256": badSignature, "X-GitHub-Hook-Installation-Target-Type": "integration", "X-GitHub-Hook-Installation-Target-ID": "1001"}
	raw := func(body io.Reader) int { return g.doRaw("POST", "/webhooks/github", "", body, hdr).Code }

	if c := raw(readerFunc(func([]byte) (int, error) { panic("read") })); c != 500 {
		t.Fatalf("panic: %d", c)
	}
	until("panic", 0)
	if c := raw(readerFunc(func([]byte) (int, error) { return 0, io.ErrUnexpectedEOF })); c != 400 {
		t.Fatalf("read error: %d", c)
	}
	until("read error", 0)
	if c := raw(io.LimitReader(readerFunc(func(p []byte) (int, error) { return len(p), nil }), 5<<20+1)); c != 413 {
		t.Fatalf("undeclared oversize: %d", c)
	}
	until("oversize", 0)
	g.want(g.deliver("ping", newDelivery(), []byte("{}")), 200, "pong", 0)
	until("signed", 0)

	slots.read = time.Minute
	_, open := g.slowServer()
	c := open("198.51.100.1")
	until("slow sender", 2)
	start := time.Now()
	expectError(t, g.deliver("ping", newDelivery(), []byte("{}")), 503, "webhook_busy")
	if d := time.Since(start); d < 250*time.Millisecond || d > 2*time.Second {
		t.Fatalf("waited %s for a slot", d)
	}
	_ = c.Close()
	until("client hung up", 0)

	slots.read = 300 * time.Millisecond
	c = open("198.51.100.1")
	until("slow sender", 2)
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || res.StatusCode != 408 {
		t.Fatalf("read deadline: %v %v", res, err)
	}
	until("read deadline", 0)

	// A waiting delivery gets the slot as soon as it is free.
	release, _ := slots.acquire(context.Background(), "x")
	time.AfterFunc(50*time.Millisecond, release)
	g.want(g.deliver("ping", newDelivery(), []byte("{}")), 200, "pong", 0)
}

// A declared length over the cap is refused without waiting for a slot.
func TestWebhookDeclaredLength(t *testing.T) {
	g := newWebhookHarness(t)
	g.srv.webhookSlots = newBodySlots(0, 0, time.Minute, time.Minute)
	expectError(t, g.deliver("push", newDelivery(), make([]byte, 5<<20+1)), 413, "request_too_large")
}

// One address holds at most 4 of the 16 slots.
func TestBodySlotsPerAddress(t *testing.T) {
	b := newBodySlots(webhookSlots, webhookAddrSlots, time.Millisecond, 0)
	got := 0
	for _, addr := range []string{"a", "b", "c", "d", "e"} {
		for range 5 {
			if _, ok := b.acquire(context.Background(), addr); ok {
				got++
			}
		}
		if addr == "a" && got != 4 {
			t.Fatalf("one address took %d slots", got)
		}
	}
	if got != 16 {
		t.Fatalf("%d slots taken", got)
	}
}
