//go:build linux

package projectservicejob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/google/uuid"
	"os"
	"path"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strings"
	"testing"
	"time"
)

type fakeDriver struct {
	calls     []string
	badHealth string
	fail      string
	installed *projectsystemd.Receipt
}

func (d *fakeDriver) call(name string) error {
	d.calls = append(d.calls, name)
	if d.fail == name {
		return errors.New("injected uncertain operation")
	}
	return nil
}
func (d *fakeDriver) Prepare(_ context.Context, _ *os.Root, s Scope, q Request, _ []byte) (Version, error) {
	if e := d.call("prepare"); e != nil {
		return Version{}, e
	}
	pub := projectpublish.Receipt{Binding: s.binding(), Source: projectfiles.Receipt{Input: projectfiles.Input{AttemptID: q.Files.Binding.RequestID, ArtifactSHA256: q.Files.ArtifactSHA256}, ManifestSHA256: strings.Repeat("a", 64)}, ManifestSHA256: strings.Repeat("b", 64)}
	spec := q.Spec
	spec.WorkingDirectory = path.Join(s.PublicationParent, s.binding().Directory(), pub.Payload())
	definition, e := projectsystemd.Render(spec)
	return Version{Spec: spec, Definition: definition.Receipt, Publication: pub, Health: q.Health, Enabled: q.Enabled}, e
}
func (d *fakeDriver) Verify(context.Context, Scope, Version) error { return d.call("verify") }
func (d *fakeDriver) Install(_ context.Context, s projectsystemd.Spec) (projectsystemd.Receipt, error) {
	v, e := projectsystemd.Render(s)
	if e != nil {
		return v.Receipt, e
	}
	if e = d.call("install"); e != nil {
		return v.Receipt, e
	}
	d.installed = &v.Receipt
	return v.Receipt, nil
}
func (d *fakeDriver) Replace(_ context.Context, old projectsystemd.Receipt, s projectsystemd.Spec) (projectsystemd.Receipt, error) {
	v, e := projectsystemd.Render(s)
	if e != nil {
		return v.Receipt, e
	}
	if d.installed == nil || *d.installed != old {
		return v.Receipt, ErrConflict
	}
	if e = d.call("replace"); e != nil {
		return v.Receipt, e
	}
	d.installed = &v.Receipt
	return v.Receipt, nil
}
func (d *fakeDriver) Start(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, d.call("start")
}
func (d *fakeDriver) Stop(context.Context, projectsystemd.Receipt) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, d.call("stop")
}
func (d *fakeDriver) Enable(context.Context, projectsystemd.Receipt, bool) (projectsystemd.Snapshot, error) {
	return projectsystemd.Snapshot{}, d.call("enable")
}
func (d *fakeDriver) Health(_ context.Context, v Version) error {
	if e := d.call("health"); e != nil {
		return e
	}
	if v.Publication.Source.ArtifactSHA256 == d.badHealth {
		return projectprocess.ErrHealth
	}
	return nil
}
func fixture(t *testing.T) (*os.Root, Scope, Request, []byte) {
	t.Helper()
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { root.Close() })
	s := Scope{Owner: projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}, PublicationParent: "/opt/published", Name: "orders", User: "orders", Group: "orders", UID: 1000, GID: 1000}
	now := time.Now().UTC()
	data := []byte("first-artifact")
	sum := sha256.Sum256(data)
	q := Request{Files: projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("c", 64), RunID: uuid.NewString(), StepID: uuid.NewString(), ActorID: uuid.NewString(), TargetID: s.Owner.TargetID, RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: s.Owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.LocalPlatform(), ArtifactSHA256: hex.EncodeToString(sum[:]), ArtifactSize: int64(len(data)), IssuedAt: now, Deadline: now.Add(time.Minute)}, Spec: projectsystemd.Spec{Identity: s.identity(), Executable: "/usr/bin/app", WorkingDirectory: s.PublicationParent + "/current", User: s.User, Group: s.Group, Restart: "on-failure", StartTimeoutSeconds: 10, StopTimeoutSeconds: 5, MemoryMaxBytes: 64 << 20, TasksMax: 64, CPUQuotaPercent: 100, Arguments: []string{}}, Health: projectprocess.Health{Kind: "none"}, Enabled: true}
	if _, e = Init(context.Background(), root, s); e != nil {
		t.Fatal(e)
	}
	return root, s, q, data
}
func next(q Request, revision int64, data []byte) Request {
	q.Files.Binding.RequestID = uuid.NewString()
	q.Files.Binding.RunID = uuid.NewString()
	q.Files.Binding.StepID = uuid.NewString()
	q.Files.Binding.LeaseEpoch = revision + 1
	q.Files.ExpectedRevision = revision
	sum := sha256.Sum256(data)
	q.Files.ArtifactSHA256 = hex.EncodeToString(sum[:])
	q.Files.ArtifactSize = int64(len(data))
	return q
}
func TestServiceJobUpgradeRollbackAndDeduplication(t *testing.T) {
	root, s, q, data := fixture(t)
	d := &fakeDriver{}
	ctx := context.Background()
	authorize := func(context.Context) error { return nil }
	first, e := execute(ctx, root, s, q, data, authorize, d)
	if e != nil || first.State != projectrunner.Succeeded || first.Revision != 1 {
		t.Fatal(first, e)
	}
	count := len(d.calls)
	again, e := execute(ctx, root, s, q, data, authorize, d)
	if e != nil || again.RequestSHA256 != first.RequestSHA256 || len(d.calls) != count {
		t.Fatal("duplicate effect", e, d.calls)
	}
	bad := []byte("second-artifact")
	second := next(q, 1, bad)
	d.badHealth = second.Files.ArtifactSHA256
	result, e := execute(ctx, root, s, second, bad, authorize, d)
	if e != nil || result.State != projectrunner.Failed || result.Reason != "health_failed_rolled_back" || result.Current.Definition != first.Current.Definition || result.Revision != 2 {
		t.Fatal(result, e)
	}
	view, e := Inspect(ctx, root, s)
	if e != nil || view.Revision != 2 || view.Records[1].Steps[4].State != "failed" {
		t.Fatal(view, e)
	}
	third := next(q, 2, data)
	result, e = execute(ctx, root, s, third, data, authorize, d)
	if e != nil || result.State != projectrunner.Succeeded {
		t.Fatal(result, e)
	}
}
func TestServiceJobUnknownBlocksReplayAndSuccessor(t *testing.T) {
	root, s, q, data := fixture(t)
	d := &fakeDriver{fail: "start"}
	authorize := func(context.Context) error { return nil }
	result, e := execute(context.Background(), root, s, q, data, authorize, d)
	if !errors.Is(e, ErrUnknown) || result.State != projectrunner.Unknown {
		t.Fatal(result, e)
	}
	before := len(d.calls)
	d.fail = ""
	if _, e = execute(context.Background(), root, s, q, data, authorize, d); !errors.Is(e, ErrUnknown) {
		t.Fatal(e)
	}
	if _, e = execute(context.Background(), root, s, next(q, 1, data), data, authorize, d); !errors.Is(e, ErrUnknown) {
		t.Fatal(e)
	}
	if before != len(d.calls) {
		t.Fatal("unknown execution replayed")
	}
}
func TestServiceJobRevocationStopsEffects(t *testing.T) {
	root, s, q, data := fixture(t)
	d := &fakeDriver{}
	checks := 0
	_, e := execute(context.Background(), root, s, q, data, func(context.Context) error {
		checks++
		if checks > 2 {
			return ErrScope
		}
		return nil
	}, d)
	if !errors.Is(e, ErrUnknown) || strings.Join(d.calls, ",") != "prepare" {
		t.Fatal(e, d.calls)
	}
}
