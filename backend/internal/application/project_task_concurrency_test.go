package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/postgres"
)

// Keep a third reader on the project so a SHARE-to-UPDATE upgrade cannot
// accidentally pass the test because the first browser request finished early.
func TestProjectConcurrentTaskPlanPanelsAndAuthorization(t *testing.T) {
	f := freezeTaskPlan(t, localReportRuntime())
	id := f.plan["id"].(string)
	path := f.srv.URL + f.plans + id
	held, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(context.Background())
	var owner string
	if err = held.QueryRow(t.Context(), `SELECT owner_id FROM release_projects WHERE id=$1 FOR SHARE`, f.project).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	type response struct {
		status int
		err    error
	}
	httpCall := func(ctx context.Context, method, url string, body []byte) response {
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return response{err: err}
		}
		req.AddCookie(f.owner)
		req.Header.Set("Origin", origin)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return response{err: err}
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		return response{res.StatusCode, err}
	}
	reads, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	result := make(chan response, 2)
	for _, suffix := range []string{"/task-bindings", "/task-archives"} {
		go func() { result <- httpCall(reads, http.MethodGet, path+suffix, nil) }()
	}
	for range 2 {
		r := <-result
		if r.err != nil || r.status != 200 {
			t.Fatalf("concurrent plan panel returned %d: %v", r.status, r.err)
		}
	}
	db := postgres.New(f.pool)
	svc := projectrelease.New(db)
	err = db.Within(reads, func(c context.Context) error {
		detail, err := svc.ReleasePlan(c, owner, f.project, id)
		if err != nil {
			return err
		}
		if err = svc.AuthorizeEnvironment(c, owner, f.project, detail.Snapshot.Environment.ID, "deploy"); err != nil {
			return err
		}
		return svc.ValidatePlanReview(c, owner, f.project, id, "", func(context.Context, string, string) error { return nil })
	})
	if err != nil {
		t.Fatal("read-only approval check upgraded its project lock", err)
	}
	if err = held.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	asset := f.plan["snapshot"].(map[string]any)["targets"].([]any)[0].(map[string]any)["assetId"]
	body, err := json.Marshal(map[string]any{"assetId": asset, "snapshotSha256": f.plan["snapshotSha256"]})
	if err != nil {
		t.Fatal(err)
	}
	writes, done := context.WithTimeout(t.Context(), 15*time.Second)
	defer done()
	gate := make(chan struct{})
	for range 2 {
		go func() { <-gate; result <- httpCall(writes, http.MethodPost, path+"/task-bindings", body) }()
	}
	close(gate)
	var statuses []int
	for range 2 {
		r := <-result
		if r.err != nil {
			t.Fatal(r.err)
		}
		statuses = append(statuses, r.status)
	}
	slices.Sort(statuses)
	if !slices.Equal(statuses, []int{200, 409}) {
		t.Fatalf("concurrent registrations: %v", statuses)
	}
}
