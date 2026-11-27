package application

import "time"

// Match the registered method and pattern. Listing runs and recording a queued
// intent need only the default API budget. Execution includes authorization,
// the bounded target lease, receipt verification and the database commit.
func projectReleaseRequestTimeout(pattern string) time.Duration {
	switch pattern {
	case "POST /api/projects/{id}/plans/{planId}/windows-runs",
		"POST /api/projects/{id}/file-runs/{runId}/start",
		"POST /api/projects/{id}/service-runs/{runId}/start":
		// Ten-minute lease; service release can also require a 30s preflight.
		return 11 * time.Minute
	case "POST /api/projects/{id}/host-preparations/{preparationId}/apply":
		return 8 * time.Minute
	case "POST /api/projects/{id}/service-operations/{operationId}/start":
		return 5*time.Minute + 20*time.Second
	case "POST /api/projects/{id}/artifacts",
		"GET /api/projects/{id}/artifacts/{artifactId}/download":
		return 5 * time.Minute
	case "POST /api/projects/{id}/windows-runs/{runId}/operations",
		"POST /api/projects/{id}/file-runs/{runId}/operations":
		return 2*time.Minute + 20*time.Second
	case "POST /api/projects/{id}/sources/{sourceId}/imports",
		"POST /api/projects/{id}/sources/{sourceId}/builds",
		"POST /api/projects/{id}/build-runs/{runId}/refresh",
		"POST /api/projects/{id}/build-runs/{runId}/cancel",
		"POST /api/projects/{id}/build-runs/{runId}/log":
		return 2 * time.Minute
	case "POST /api/projects/{id}/windows-runs/{runId}/reconcile":
		// Preparation status, abandon and execution lookup are bounded separately.
		return time.Minute
	case "POST /api/projects/{id}/service-runs/{runId}/preflight",
		"POST /api/projects/{id}/host-preparations/{preparationId}/check":
		return 45 * time.Second
	case "POST /api/projects/{id}/plans/{planId}/preflight/ssh",
		"POST /api/projects/{id}/probe-runs/{runId}/start",
		"POST /api/projects/{id}/file-runs/{runId}/reconcile",
		"POST /api/projects/{id}/file-runs/{runId}/confirm-applied",
		"POST /api/projects/{id}/service-runs/{runId}/reconcile",
		"POST /api/projects/{id}/file-operations/{operationId}/reconcile",
		"POST /api/projects/{id}/service-operations/{operationId}/reconcile",
		"POST /api/projects/{id}/service-operations/{operationId}/resolve-interrupted",
		"POST /api/projects/{id}/windows-operations/{operationId}/reconcile",
		"GET /api/projects/{id}/file-runs/{runId}/compose-runtime",
		"GET /api/projects/{id}/file-runs/{runId}/iis-runtime",
		"GET /api/projects/{id}/service-runs/{runId}/runtime",
		"GET /api/projects/{id}/service-runs/{runId}/logs",
		"GET /api/projects/{id}/windows-runs/{runId}/runtime",
		"GET /api/projects/{id}/windows-runs/{runId}/logs":
		return 35 * time.Second
	}
	return 0
}
