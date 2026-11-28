package application

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestProjectReleaseRequestTimeout(t *testing.T) {
	mux := http.NewServeMux()
	register := func(pattern string, _ func(http.ResponseWriter, *http.Request) error) {
		mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	}
	app := &App{}
	app.routesProjectRelease(register)
	app.routesProjectSources(register)
	app.routesProjectPreflight(register)
	app.routesProjectArtifacts(register)
	app.routesProjectProbes(register)
	cases := []struct {
		method, path string
		want         time.Duration
	}{
		{"POST", "plans/p/windows-runs", 11 * time.Minute},
		{"POST", "file-runs/r/start", 11 * time.Minute},
		{"POST", "service-runs/r/start", 11 * time.Minute},
		{"POST", "host-preparations/h/apply", 8 * time.Minute},
		{"POST", "service-operations/o/start", 5*time.Minute + 20*time.Second},
		{"POST", "file-runs/r/operations", 2*time.Minute + 20*time.Second},
		{"POST", "windows-runs/r/operations", 2*time.Minute + 20*time.Second},
		{"POST", "sources/s/imports", 2 * time.Minute},
		{"POST", "sources/s/builds", 2 * time.Minute},
		{"POST", "build-runs/r/cancel", 2 * time.Minute},
		{"POST", "windows-runs/r/reconcile", time.Minute},
		{"POST", "host-preparations/h/check", 45 * time.Second},
		{"POST", "plans/p/preflight/ssh", 35 * time.Second},
		{"GET", "file-runs/r/compose-runtime", 35 * time.Second},
		{"GET", "file-runs/r/iis-runtime", 35 * time.Second},
		{"POST", "windows-operations/o/reconcile", 35 * time.Second},
		{"POST", "artifacts", 5 * time.Minute},
		{"GET", "artifacts/a/download", 5 * time.Minute},
		{"GET", "sources/s/imports", 0},
		{"POST", "plans/p/file-runs", 0},
		{"POST", "file-runs/r/cancel", 0},
		{"GET", "windows-runs/r/operations", 0},
		{"POST", "host-preparations/h/approve", 0},
		{"POST", "unrelated/start", 0},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			_, pattern := mux.Handler(httptest.NewRequest(tc.method, "/api/projects/foo/"+tc.path, nil))
			if pattern == "" && tc.path != "unrelated/start" {
				t.Fatal("missing route")
			}
			if got := projectReleaseRequestTimeout(pattern); got != tc.want {
				t.Fatalf("%s timeout = %s, want %s", pattern, got, tc.want)
			}
		})
	}
}
