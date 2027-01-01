package api

import (
	"context"
	"testing"

	"infrapilot/internal/store"
)

// G-1: a manual deployment of the branch tip, started before a push that is
// live already, must not put the older commit back. One that names a commit
// (a rollback) still wins, and so does one started after the push.
func TestManualTipLosesToNewerLivePush(t *testing.T) {
	for name, tc := range map[string]struct {
		ref, pushStatus string
		want            store.ClaimResult
	}{
		"tip, push live":      {"HEAD", "deployed", store.ClaimLost},
		"tip, push deploying": {"HEAD", "deploying", store.ClaimBusy}, // waits: the push may still fail
		"tip, push failed":    {"HEAD", "failed", store.ClaimWon},
		"commit, push live":   {shaA, "deployed", store.ClaimWon},
	} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			expectStatus(t, g.do("POST", "/services/"+f.ServiceID+"/deploy", g.token(f.UserID), map[string]any{"commitSha": tc.ref}), 200)
			m := g.deployments(f.ServiceID)[0]
			g.push(shaB, 202, "deployed:1", 1)
			p := g.deployments(f.ServiceID)[0]
			g.exec(`UPDATE "Deployment" SET "status"=$2::"DeploymentStatus" WHERE "id"=$1`, p.ID, tc.pushStatus)
			res, err := g.st.ClaimDeploy(context.Background(), m.ID)
			if err != nil || res != tc.want {
				t.Fatalf("claim %v, %v; want %v", res, err, tc.want)
			}
			if got, _ := g.st.GetDeployment(context.Background(), m.ID); tc.want == store.ClaimLost &&
				(got.Status != store.StatusFailed || len(got.Warnings) != 1) {
				t.Errorf("lost row %s %v", got.Status, got.Warnings)
			}
			if tc.want != store.ClaimLost {
				return
			}
			expectStatus(t, g.do("POST", "/services/"+f.ServiceID+"/deploy", g.token(f.UserID), map[string]any{"commitSha": "HEAD"}), 200)
			if res, err := g.st.ClaimDeploy(context.Background(), g.deployments(f.ServiceID)[0].ID); err != nil || res != store.ClaimWon {
				t.Errorf("a tip deployment started after the push: %v, %v", res, err)
			}
		})
	}
}

// G-3: a push that waits is not deployed after the owner changed what it
// stood for; other settings leave it alone.
func TestQueuedPushAfterSettingsChange(t *testing.T) {
	for name, tc := range map[string]struct {
		patch map[string]any
		want  string
	}{
		"auto-deploy off": {map[string]any{"autoDeploy": false}, store.StatusFailed},
		"branch":          {map[string]any{"branch": "dev"}, store.StatusFailed},
		"unlinked":        {map[string]any{"github": nil}, store.StatusFailed},
		"other repo":      {map[string]any{"repoUrl": "https://github.com/acme/other"}, store.StatusFailed},
		"same branch":     {map[string]any{"branch": "main"}, store.StatusQueued},
		"start command":   {map[string]any{"startCommand": "node x.js"}, store.StatusQueued},
	} {
		t.Run(name, func(t *testing.T) {
			g := newWebhookHarness(t)
			f := g.linked()
			g.push(shaA, 202, "deployed:1", 1)
			expectStatus(t, g.patch(g.token(f.UserID), f.ServiceID, tc.patch), 200)
			d := g.deployments(f.ServiceID)[0]
			if d.Status != tc.want || (len(d.Warnings) == 1) != (tc.want == store.StatusFailed) {
				t.Errorf("status %s, warnings %v; want %s", d.Status, d.Warnings, tc.want)
			}
		})
	}
}
