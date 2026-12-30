// Package logs stores container logs in two tiers: Redis (last 10 minutes,
// plus pub/sub for live viewers) and ClickHouse (queryable history, 30 days).
package logs

import "time"

// Entry is one log line. The JSON shape is what the UI and the Redis pub/sub
// channel have always used.
type Entry struct {
	DeploymentID string `json:"deploymentId"`
	// Source is stdout | stderr (container output), system (worker notes on
	// a container stream; from Plan 4 Task 10 also the one [error] line of a
	// failed deploy step: variables, settings, health check), build (the
	// build log, Task 7: lines prefixed [clone], [detect], [build], [push],
	// [info], [hint], [error]) or predeploy (Task 10: the pre-deploy
	// command's output, unprefixed, plus [info]/[error] lines). ClickHouse
	// stores it as LowCardinality(String), so a new source needs no schema
	// change.
	Source    string `json:"source"`
	Message   string `json:"message"`
	Timestamp string `json:"timestamp"`
}

// FormatTime renders t like JavaScript's Date.toISOString().
func FormatTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z07:00") }

// ParseTime reads a FormatTime value, falling back to now for malformed input.
func ParseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Now().UTC()
	}
	return t
}
