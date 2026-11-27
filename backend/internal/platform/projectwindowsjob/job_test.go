package projectwindowsjob

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectscm"
	"strings"
	"testing"
	"time"
)

type memoryStore struct {
	raw           []byte
	saves, failAt int
	afterSave     func(View)
}

func (m *memoryStore) load() (View, error) { var v View; e := json.Unmarshal(m.raw, &v); return v, e }
func (m *memoryStore) save(v View) error {
	m.saves++
	if m.saves == m.failAt {
		return errors.New("disk failure")
	}
	raw, e := json.Marshal(v)
	if e == nil {
		m.raw = raw
		if m.afterSave != nil {
			m.afterSave(v)
		}
	}
	return e
}

type fakeDriver struct {
	installed       *Version
	calls           []string
	fail, badHealth string
	after           func(string)
}

func (d *fakeDriver) call(name string) error {
	d.calls = append(d.calls, name)
	if d.after != nil {
		d.after(name)
	}
	if d.fail == name {
		return errors.New("uncertain native operation")
	}
	return nil
}
func (d *fakeDriver) Verify(context.Context, Version) error  { return d.call("verify") }
func (d *fakeDriver) Inspect(context.Context, Version) error { return d.call("inspect") }
func (d *fakeDriver) Install(_ context.Context, old *Version, next Version) error {
	if old != nil && (d.installed == nil || digest(old) != digest(d.installed)) {
		return ErrConflict
	}
	if e := d.call("install"); e != nil {
		return e
	}
	d.installed = &next
	return nil
}
func (d *fakeDriver) Identity(context.Context, Version) error { return d.call("identity") }
func (d *fakeDriver) Start(context.Context, Version) error    { return d.call("start") }
func (d *fakeDriver) Stop(context.Context, Version) error     { return d.call("stop") }
func (d *fakeDriver) Health(_ context.Context, v Version) error {
	if e := d.call("health"); e != nil {
		return e
	}
	if v.Publication.Source.ArtifactSHA256 == d.badHealth {
		return projectprocess.ErrHealth
	}
	return nil
}
func fixture(t *testing.T) (Scope, Request, *memoryStore) {
	t.Helper()
	s := Scope{Owner: projectfilejob.Owner{ProjectID: uuid.NewString(), UnitID: uuid.NewString(), TargetID: uuid.NewString(), RunnerID: uuid.NewString()}, Name: "orders", PublicationRoot: `C:\PDR\publications`, WrapperSHA256: strings.Repeat("f", 64), Account: "LocalService"}
	s.Binding = projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: s.Owner.ProjectID, UnitID: s.Owner.UnitID}, ReaderSID: "S-1-5-80-1-2-3-4-5"}
	s.WrapperExecutable = s.PublicationRoot + `\` + s.Binding.Directory() + `\nt-app-runner.exe`
	now := time.Now().UTC().Add(-time.Second)
	q := Request{Files: projectrunner.FileRequest{Binding: projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: s.Owner.ProjectID, PlanID: uuid.NewString(), PlanSHA256: strings.Repeat("a", 64), RunID: uuid.NewString(), TargetID: s.Owner.TargetID, StepID: uuid.NewString(), ActorID: uuid.NewString(), RunnerID: s.Owner.RunnerID, LeaseEpoch: 1}, UnitID: s.Owner.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "windows", Architecture: "amd64"}, ArtifactSHA256: strings.Repeat("b", 64), ArtifactSize: 100, IssuedAt: now, Deadline: now.Add(time.Minute)}}
	setVersion(s, &q)
	if e := q.Validate(s); e != nil {
		t.Fatal(e)
	}
	store := &memoryStore{}
	if e := store.save(View{Scope: s, Records: []Record{}}); e != nil {
		t.Fatal(e)
	}
	return s, q, store
}
func setVersion(s Scope, q *Request) {
	q.Desired = Version{ConfigSHA256: strings.Repeat("c", 64), Publication: projectpublish.WindowsReceipt{Binding: s.Binding, Source: projectfiles.Receipt{Input: projectfiles.Input{AttemptID: q.Files.Binding.RequestID, ArtifactSHA256: q.Files.ArtifactSHA256}, ManifestSHA256: strings.Repeat("d", 64), ExpandedSize: 10, FileCount: 1, EntryCount: 1}, ManifestSHA256: strings.Repeat("e", 64)}, Health: projectprocess.Health{Kind: "tcp", Port: 18080, Timeout: time.Second, Interval: time.Millisecond, Attempts: 1}}
	q.Desired.Spec = projectscm.Spec{Identity: s.identity(), DisplayName: "Next Terminal " + s.Name, Executable: s.WrapperExecutable, Arguments: []string{"--service", s.identity().ServiceName(), "--config", s.configPath(q.Desired), "--config-sha256", q.Desired.ConfigSHA256}, Account: s.Account, StartMode: "manual", StartTimeoutSeconds: 30, StopTimeoutSeconds: 10}
}

func TestNativeSCMVersionBindsEntryAndAccount(t *testing.T) {
	s, q, _ := fixture(t)
	s.NativeExecutable = "bin/orders.exe"
	s.NativeWorkingDirectory = `C:\Windows\System32`
	s.WrapperExecutable = ""
	s.WrapperSHA256 = ""
	v := q.Desired
	v.Spec = nativeSpec(s, v.Publication, []string{"--port", "8080"})
	want, e := projectscm.Render(v.Spec)
	if e != nil {
		t.Fatal(e)
	}
	v.ConfigSHA256 = want.Receipt.SHA256
	if e = v.validate(s); e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*Version){
		func(x *Version) { x.Spec.Executable = `C:\Windows\other.exe` },
		func(x *Version) { x.Spec.Account = "LocalSystem" },
		func(x *Version) { x.Spec.Arguments = []string{"--changed"} },
		func(x *Version) { x.Publication.Source.AttemptID = uuid.NewString() },
	} {
		copy := v
		change(&copy)
		if copy.validate(s) == nil {
			t.Fatal("changed native service accepted")
		}
	}
	s, q2, data, _, _, _ := prepareFixture(t)
	s.NativeExecutable = q2.Program.Executable
	s.NativeWorkingDirectory = `C:\Windows\System32`
	s.WrapperExecutable = ""
	s.WrapperSHA256 = ""
	if e = ValidatePayload(context.Background(), s, q2, data); e == nil {
		t.Fatal("non-PE archive accepted as native executable")
	}
}
func next(s Scope, q Request) Request {
	q.Files.Binding.RequestID = uuid.NewString()
	q.Files.Binding.RunID = uuid.NewString()
	q.Files.Binding.StepID = uuid.NewString()
	q.Files.Binding.LeaseEpoch++
	q.Files.ExpectedRevision++
	q.Files.ArtifactSHA256 = digest(q.Files.Binding)
	setVersion(s, &q)
	return q
}
func allow(context.Context) error { return nil }
func TestWindowsSwitchUpgradeFailureRestoresAndDeduplicates(t *testing.T) {
	s, q, store := fixture(t)
	d := &fakeDriver{}
	ctx := context.Background()
	first, e := apply(ctx, s, q, store, d, allow)
	if e != nil || first.State != projectrunner.Succeeded {
		t.Fatal(first, e)
	}
	count := len(d.calls)
	if _, e = apply(ctx, s, q, store, d, allow); e != nil || len(d.calls) != count {
		t.Fatal("duplicate effects", e, d.calls)
	}
	second := next(s, q)
	d.badHealth = second.Files.ArtifactSHA256
	failed, e := apply(ctx, s, second, store, d, allow)
	if e != nil || failed.State != projectrunner.Failed || failed.Current == nil || digest(failed.Current) != digest(first.Current) || digest(failed.Installed) != digest(first.Installed) {
		t.Fatal(failed, e)
	}
	if failed.Reason != "health_failed_restored" {
		t.Fatal(failed.Reason)
	}
	third := next(s, second)
	d.badHealth = ""
	if _, e = apply(ctx, s, third, store, d, allow); e != nil {
		t.Fatal(e)
	}
	changed := third
	changed.Desired.Health.Port++
	if _, e = apply(ctx, s, changed, store, d, allow); !errors.Is(e, ErrConflict) {
		t.Fatal("request substitution", e)
	}
}
func TestWindowsSwitchUnknownBlocksSuccessors(t *testing.T) {
	for _, failure := range []string{"install", "identity", "start", "health"} {
		t.Run(failure, func(t *testing.T) {
			s, q, store := fixture(t)
			d := &fakeDriver{fail: failure}
			r, e := apply(context.Background(), s, q, store, d, allow)
			if !errors.Is(e, ErrUnknown) || r.State != projectrunner.Unknown {
				t.Fatal(r, e)
			}
			count := len(d.calls)
			if _, e = apply(context.Background(), s, q, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != count {
				t.Fatal("uncertain retry", e)
			}
			if _, e = apply(context.Background(), s, next(s, q), store, d, allow); !errors.Is(e, ErrUnknown) {
				t.Fatal("uncertain successor", e)
			}
		})
	}
}
func TestWindowsSwitchAuthorizationAndWriteAhead(t *testing.T) {
	s, q, store := fixture(t)
	d := &fakeDriver{}
	ctx := context.Background()
	store.failAt = store.saves + 1
	if _, e := apply(ctx, s, q, store, d, allow); !errors.Is(e, ErrUnknown) {
		t.Fatal(e)
	}
	if len(d.calls) != 1 || d.calls[0] != "verify" {
		t.Fatal("effect before durable admission", d.calls)
	}
	store.failAt = 0
	if _, e := apply(ctx, s, q, store, d, allow); e != nil {
		t.Fatal(e)
	}
	denied := false
	d.after = func(name string) {
		if name == "stop" {
			denied = true
		}
	}
	_, e := apply(ctx, s, next(s, q), store, d, func(context.Context) error {
		if denied {
			return projectrunner.ErrDenied
		}
		return nil
	})
	if !errors.Is(e, ErrUnknown) || !errors.Is(e, projectrunner.ErrDenied) {
		t.Fatal(e)
	}
	if d.calls[len(d.calls)-1] != "stop" {
		t.Fatal("continued after revoked permission", d.calls)
	}
}
func TestWindowsSwitchInitialHealthFailureStops(t *testing.T) {
	s, q, store := fixture(t)
	d := &fakeDriver{badHealth: q.Files.ArtifactSHA256}
	r, e := apply(context.Background(), s, q, store, d, allow)
	if e != nil || r.State != projectrunner.Failed || r.Current != nil || r.Installed == nil || r.Reason != "health_failed_stopped" {
		t.Fatal(r, e)
	}
}

func TestWindowsJournalRejectsImpossibleCompletion(t *testing.T) {
	s, q, store := fixture(t)
	if _, e := apply(context.Background(), s, q, store, &fakeDriver{}, allow); e != nil {
		t.Fatal(e)
	}
	for _, mutation := range []struct {
		name string
		edit func(*Record)
	}{
		{"missing health", func(r *Record) { r.Steps = r.Steps[:len(r.Steps)-1] }},
		{"reordered effects", func(r *Record) { r.Steps[0], r.Steps[1] = r.Steps[1], r.Steps[0] }},
		{"false failure", func(r *Record) { r.State = projectrunner.Failed; r.Reason = "health_failed_restored" }},
		{"failed install", func(r *Record) { r.Steps[0].State = "failed" }},
		{"false reason", func(r *Record) { r.Reason = "health_failed_stopped" }},
	} {
		t.Run(mutation.name, func(t *testing.T) {
			v, e := store.load()
			if e != nil {
				t.Fatal(e)
			}
			mutation.edit(&v.Records[0])
			if e = v.validate(s); !errors.Is(e, ErrInvalid) {
				t.Fatal("impossible journal accepted", e)
			}
		})
	}
}

func TestWindowsSwitchEveryJournalFailureFencesEffects(t *testing.T) {
	// Admission, four intent/result pairs, and terminal completion.
	for fail := 1; fail <= 10; fail++ {
		t.Run(string(rune('A'+fail-1)), func(t *testing.T) {
			s, q, store := fixture(t)
			store.failAt = store.saves + fail
			d := &fakeDriver{}
			_, e := apply(context.Background(), s, q, store, d, allow)
			if !errors.Is(e, ErrUnknown) {
				t.Fatal("write failure was hidden", fail, e)
			}
			count := len(d.calls)
			v, e := store.load()
			if e != nil {
				t.Fatal(e)
			}
			if len(v.Records) > 0 {
				if _, e = apply(context.Background(), s, q, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != count {
					t.Fatal("write failure replayed", fail, e, d.calls)
				}
			} else if count != 1 {
				t.Fatal("effects before admission", d.calls)
			}
		})
	}
}

func TestWindowsSwitchCancellationInsideAuthorization(t *testing.T) {
	s, q, store := fixture(t)
	d := &fakeDriver{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, e := apply(ctx, s, q, store, d, func(context.Context) error { cancel(); return nil }); !errors.Is(e, context.Canceled) || len(d.calls) != 0 {
		t.Fatal(e, d.calls)
	}
}

func TestWindowsSwitchRevocationWhilePersistingIntent(t *testing.T) {
	s, q, store := fixture(t)
	denied := false
	d := &fakeDriver{}
	store.afterSave = func(v View) {
		if len(v.Records) > 0 && len(v.Records[0].Steps) > 0 {
			denied = true
		}
	}
	r, e := apply(context.Background(), s, q, store, d, func(context.Context) error {
		if denied {
			return projectrunner.ErrDenied
		}
		return nil
	})
	if !errors.Is(e, ErrUnknown) || !errors.Is(e, projectrunner.ErrDenied) || r.State != projectrunner.Unknown {
		t.Fatal(r, e)
	}
	if len(d.calls) != 1 || d.calls[0] != "verify" {
		t.Fatal("effect after permission revoked during storage wait", d.calls)
	}
}
