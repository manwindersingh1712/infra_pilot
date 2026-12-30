package workflows

import (
	"math"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"infrapilot/internal/store"
)

// worstCase is the longest an activity with these options can take from its
// first schedule to its final result, counting only time the SDK bounds:
// every attempt runs its full StartToClose and every retry waits its full
// backoff, capped by ScheduleToClose when that is set. Queue time
// (ScheduleToStart, unset here) is not bounded by any option.
func worstCase(t *testing.T, name string, o workflow.ActivityOptions) time.Duration {
	t.Helper()
	bound := time.Duration(-1)
	if p := o.RetryPolicy; p != nil && p.MaximumAttempts > 0 && o.StartToCloseTimeout > 0 {
		initial := p.InitialInterval
		if initial == 0 {
			initial = time.Second // Temporal default
		}
		coef := p.BackoffCoefficient
		if coef == 0 {
			coef = 2 // Temporal default
		}
		maxIv := p.MaximumInterval
		if maxIv == 0 {
			maxIv = 100 * initial // Temporal default
		}
		d := time.Duration(p.MaximumAttempts) * o.StartToCloseTimeout
		for i := 1; i < int(p.MaximumAttempts); i++ {
			iv := time.Duration(math.Min(float64(initial)*math.Pow(coef, float64(i-1)), float64(maxIv)))
			d += iv
		}
		bound = d
	}
	if o.ScheduleToCloseTimeout > 0 && (bound < 0 || o.ScheduleToCloseTimeout < bound) {
		bound = o.ScheduleToCloseTimeout
	}
	if bound < 0 {
		t.Fatalf("%s has no bounded worst case (unlimited attempts and no ScheduleToClose)", name)
	}
	return bound
}

func TestWorstCaseHelper(t *testing.T) {
	// 6 x 2 m plus backoff 10+20+40+80+160 s.
	if got, want := worstCase(t, "short", shortOptions()), 12*time.Minute+310*time.Second; got != want {
		t.Fatalf("short worst case = %s, want %s", got, want)
	}
	// 3 x 10 m plus backoff 10+20 s.
	if got, want := worstCase(t, "run", runOptions()), 30*time.Minute+30*time.Second; got != want {
		t.Fatalf("run worst case = %s, want %s", got, want)
	}
	if got := worstCase(t, "predeploy", preDeployOptions()); got != 15*time.Minute {
		t.Fatalf("predeploy worst case = %s", got)
	}
	if got := worstCase(t, "commit", commitOptions()); got != 30*time.Minute {
		t.Fatalf("commit worst case = %s", got)
	}
	capped := workflow.ActivityOptions{StartToCloseTimeout: time.Hour, ScheduleToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 3}}
	if got := worstCase(t, "capped", capped); got != time.Minute {
		t.Fatalf("ScheduleToClose must cap the attempts: %s", got)
	}
}

// TestDeployingStaleWindowExceedsDeployPhase pins STAFF-3. ClaimDeploy treats
// a deploying row whose updatedAt is older than store.DeployingStaleAfter as
// abandoned, and nothing refreshes updatedAt while the row is deploying. The
// window must therefore exceed every activity that can run between a won
// ClaimDeploy and the row leaving deploying (MarkDeployed or MarkFailed),
// including the failure cleanup. The list is the union of the managed and the
// non-managed path, so it over-counts slightly; that is the safe direction.
func TestDeployingStaleWindowExceedsDeployPhase(t *testing.T) {
	phase := []struct {
		name string
		opts workflow.ActivityOptions
	}{
		{"EnsureNetwork", shortOptions()},
		{"EnsureCredentials", shortOptions()},
		{"EnsureVolume", shortOptions()},
		{"RetirePrevious (managed, pre-run)", shortOptions()},
		{"PreDeploy", preDeployOptions()}, // Plan 4 Task 10, CTO-6: 15 min, one attempt
		{"RunContainer", runOptions()},
		{"WaitHealthy", healthOptions()},
		{"SwitchRoute", routeOptions()},
		{"MarkDeployed", commitOptions()},
		{"RevertRoute (cleanup)", shortOptions()},
		{"RemoveContainer (cleanup)", shortOptions()},
		{"MarkFailed (cleanup)", shortOptions()},
	}
	var sum time.Duration
	for _, a := range phase {
		w := worstCase(t, a.name, a.opts)
		t.Logf("%-36s %s", a.name, w)
		sum += w
	}
	t.Logf("deploy-phase worst case %s, stale window %s", sum, store.DeployingStaleAfter)
	if store.DeployingStaleAfter <= sum {
		t.Fatalf("store.DeployingStaleAfter = %s must exceed the deploy-phase worst case %s", store.DeployingStaleAfter, sum)
	}
}
