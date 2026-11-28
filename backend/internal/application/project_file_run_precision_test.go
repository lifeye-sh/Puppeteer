//go:build linux

package application

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
)

func TestProjectFileRunStoredTimePrecision(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, app, server := r02Server(t, false)
	owner := loginAs(t, server, "accept-admin")
	f := fileRunFixture(t, app, server, owner, "file-precision")
	ctx := context.Background()
	base := "/api/projects/" + f.Project
	list := base + "/plans/" + f.Plan + "/file-runs"
	run := postID(t, server, list, f.Input, owner)
	detail := base + "/file-runs/" + run
	auth := projectrelease.ReviewAuthorize(app.projectProbeAuthorization("127.0.0.1"))
	store := app.projectFileStore("", "fixture")
	target, err := app.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	dispatch, err := store.Begin(ctx, f.Actor, f.Project, run, fileTarget(target), auth)
	if err != nil {
		t.Fatal(err)
	}

	// Model a sender with a nanosecond clock before executing the request.
	// Passing time.Time parameters uses the pgx timestamptz binary codec.
	q := dispatch.Request
	q.IssuedAt = q.IssuedAt.Add(999 * time.Nanosecond)
	q.Deadline = q.Deadline.Add(999 * time.Nanosecond)
	digest, err := q.Digest()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `UPDATE release_file_runs SET request=$2,request_sha256=$3,started_at=$4,deadline=$5 WHERE id=$1`,
		run, data, digest, q.IssuedAt, q.Deadline)
	if err != nil {
		t.Fatal(err)
	}
	guard := func(c context.Context) error {
		return store.Guard(c, f.Actor, f.Project, run, dispatch.ClaimToken, auth)
	}
	raw, err := app.connectivity.ApplyAgentFiles(ctx, target, q, dispatch.Artifact, guard)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Complete(ctx, f.Actor, f.Project, run, dispatch.ClaimToken, raw, auth); err != nil {
		t.Fatal(err)
	}
	res := call(t, server.URL, "GET", list, nil, owner, origin)
	expect(t, res, 200)
	if object(t, res)["total"] != float64(1) {
		t.Fatal("missing run")
	}
	res = call(t, server.URL, "GET", detail, nil, owner, origin)
	expect(t, res, 200)
	view := object(t, res)
	if view["id"] != run || view["state"] != "succeeded" || view["revision"] != float64(1) || len(view["events"].([]any)) != 3 {
		t.Fatal("incomplete receipt")
	}

	// Crossing even one stored microsecond invalidates either binding.
	for _, times := range [][2]time.Time{
		{q.IssuedAt.Add(time.Microsecond), q.Deadline},
		{q.IssuedAt, q.Deadline.Add(-time.Microsecond)},
	} {
		if _, err = pool.Exec(ctx, "UPDATE release_file_runs SET started_at=$2,deadline=$3 WHERE id=$1", run, times[0], times[1]); err != nil {
			t.Fatal(err)
		}
		expect(t, call(t, server.URL, "GET", list, nil, owner, origin), 409)
		expect(t, call(t, server.URL, "GET", detail, nil, owner, origin), 409)
	}
	// Changing JSON within the same microsecond still breaks the original hash.
	q.Deadline = q.Deadline.Add(-time.Nanosecond)
	data, err = json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE release_file_runs SET request=$2,started_at=$3,deadline=$4 WHERE id=$1", run, data, q.IssuedAt, q.Deadline); err != nil {
		t.Fatal(err)
	}
	expect(t, call(t, server.URL, "GET", detail, nil, owner, origin), 409)
}
