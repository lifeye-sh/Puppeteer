//go:build linux

package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"os"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"testing"
	"time"
)

// Transport acceptance only: all writes are inside this test's private root.
// The production coordinator must persist a run before invoking this transport.
func TestProjectFileAgentTLSAndDurableReplay(t *testing.T) {
	t.Setenv("NT_TEST_TRANSPORT", "https")
	pool, a, srv := r02Server(t, false)
	ctx := context.Background()
	owner := loginAs(t, srv, "accept-admin")
	f := planFixture(t, srv, owner, "file-agent-tls")
	response := call(t, srv.URL, "POST", "/api/projects/"+f.Project+"/plans", f.Input, owner, origin)
	expect(t, response, 200)
	plan := object(t, response)
	var actor string
	if err := pool.QueryRow(ctx, "SELECT owner_id FROM release_projects WHERE id=$1", f.Project).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	c := enrolledProbeAgent(t, srv, owner)
	c.ProbeAssetID = f.Asset
	if err := a.bindAgentProbe(ctx, actor, c.AgentID, f.Asset, 1, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	stop := startProbeAgent(t, c)
	if _, err := a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit); !errors.Is(err, projectrunner.ErrUnsupported) {
		t.Fatal("read-only agent enabled files", err)
	}
	stop()
	name := t.TempDir()
	if err := os.Chmod(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	scope := projectfilejob.Owner{ProjectID: f.Project, UnitID: f.Unit, TargetID: f.Asset, RunnerID: c.AgentID}
	if _, err = projectfilejob.Init(ctx, root, scope); err != nil {
		t.Fatal(err)
	}
	c.FileUnits = []agent.FileUnit{{ProjectID: f.Project, UnitID: f.Unit, Root: name}}
	stop = startProbeAgent(t, c)
	target, err := a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, uuid.NewString()); !errors.Is(err, projectrunner.ErrUnsupported) {
		t.Fatal("unlisted unit advertised", err)
	}
	data := projectZIP(t, "index.html")
	sum := sha256.Sum256(data)
	now := time.Now().UTC()
	q := projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: f.Project, PlanID: plan["id"].(string), PlanSHA256: plan["snapshotSha256"].(string), RunID: uuid.NewString(), TargetID: f.Asset, StepID: uuid.NewString(), ActorID: actor, RunnerID: c.AgentID, LeaseEpoch: 1}, UnitID: f.Unit, Operation: projectrunner.ApplyFiles, Platform: projectrunner.LocalPlatform(), ArtifactSHA256: hex.EncodeToString(sum[:]), ArtifactSize: int64(len(data)), IssuedAt: now, Deadline: now.Add(2 * time.Minute)}
	authorize := func(c context.Context) error { return a.projectProbeAuthorization("127.0.0.1")(c, actor, f.Asset) }
	if _, err = a.connectivity.ApplyAgentFiles(ctx, target, q, data, func(context.Context) error { return fault.Denied }); !errors.Is(err, fault.Denied) {
		t.Fatal("unauthorized dispatch", err)
	}
	raw, err := a.connectivity.ApplyAgentFiles(ctx, target, q, data, authorize)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := projectrunner.DecodeFileReceipt(raw, q)
	if err != nil || receipt.Revision != 1 {
		t.Fatal(receipt, err)
	}
	files, err := root.OpenRoot("files")
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	current, v, err := projectfiles.OpenCurrent(ctx, files, projectfiles.ReleaseOwner{ProjectID: f.Project, UnitID: f.Unit})
	if err != nil || v.Revision != 1 {
		t.Fatal(v, err)
	}
	current.Close()
	// Reconnecting changes the transport epoch; the local durable execution ID
	// still returns the original historical receipt without a second activation.
	stop()
	stop = startProbeAgent(t, c)
	defer stop()
	target, err = a.connectivity.ResolveAgentFiles(ctx, f.Asset, f.Project, f.Unit)
	if err != nil {
		t.Fatal(err)
	}
	again, err := a.connectivity.ApplyAgentFiles(ctx, target, q, data, authorize)
	if err != nil || string(again) != string(raw) {
		t.Fatal("reconnect replay", err)
	}
	view, err := projectfilejob.Inspect(ctx, root, scope)
	if err != nil || len(view.Records) != 1 {
		t.Fatal(view, err)
	}
	// Live permission checks still apply to a historical replay.
	if _, err = a.connectivity.ApplyAgentFiles(ctx, target, q, data, func(context.Context) error { return fault.Denied }); !errors.Is(err, fault.Denied) {
		t.Fatal("replay bypassed authorization", err)
	}
}
