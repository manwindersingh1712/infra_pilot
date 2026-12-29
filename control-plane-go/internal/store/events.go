package store

// Outbox event types. The Node API writes the first two; the Go worker starts
// DeployWorkflow for both (the workflow decides whether to build).
const (
	EventBuildRequested  = "build.requested"
	EventDeployRequested = "deploy.requested"
	// EventTeardownRequested starts TeardownWorkflow; payload {serviceId, purgeData}.
	EventTeardownRequested = "teardown.requested"
	// EventDetectRequested starts DetectWorkflow for one DetectRun (CTO-3).
	// Nothing writes it before Plan 4 Task 11.
	EventDetectRequested = "detect.requested"
)
