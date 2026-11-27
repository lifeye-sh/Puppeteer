package projectwindowsjob

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectwrapper"
)

type memoryPreparation struct {
	raw           []byte
	saves, failAt int
	afterSave     func(Preparation)
}

func (m *memoryPreparation) loadPreparation() (Preparation, error) {
	var p Preparation
	if m.raw == nil {
		return p, os.ErrNotExist
	}
	e := json.Unmarshal(m.raw, &p)
	return p, e
}
func (m *memoryPreparation) savePreparation(p Preparation) error {
	m.saves++
	if m.saves == m.failAt {
		return errors.New("preparation disk failure")
	}
	raw, e := json.Marshal(p)
	if e == nil {
		m.raw = raw
		if m.afterSave != nil {
			m.afterSave(p)
		}
	}
	return e
}

type fakePreparation struct {
	s     Scope
	q     Request
	calls []string
	fail  string
	after func(string)
}

func (d *fakePreparation) call(name string) error {
	d.calls = append(d.calls, name)
	if d.after != nil {
		d.after(name)
	}
	if d.fail == name {
		return errors.New("uncertain prepare operation")
	}
	return nil
}
func (d *fakePreparation) Check(context.Context) error { return d.call("check") }
func (d *fakePreparation) Stage(_ context.Context, in projectfiles.Input, _ []byte) (projectfiles.Receipt, error) {
	c := d.q.Desired.Publication.Source
	c.Input = in
	return c, d.call("stage")
}
func (d *fakePreparation) Publish(_ context.Context, c projectfiles.Receipt) (projectpublish.WindowsReceipt, error) {
	p := d.q.Desired.Publication
	p.Source = c
	return p, d.call("publish")
}
func (d *fakePreparation) Configure(_ context.Context, p projectpublish.WindowsReceipt, _ projectwrapper.Program, h projectprocess.Health) (Version, error) {
	v := d.q.Desired
	v.Publication = p
	v.Health = h
	return v, d.call("configure")
}
func (d *fakePreparation) Verify(context.Context, Version) error { return d.call("verify") }
func prepareFixture(t *testing.T) (Scope, PrepareRequest, []byte, *memoryStore, *memoryPreparation, *fakePreparation) {
	t.Helper()
	s, q, jobs := fixture(t)
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	entry, e := archive.Create("app.exe")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = entry.Write([]byte("1234567890")); e != nil {
		t.Fatal(e)
	}
	if e = archive.Close(); e != nil {
		t.Fatal(e)
	}
	raw := data.Bytes()
	sum := sha256.Sum256(raw)
	q.Files.ArtifactSHA256 = hex.EncodeToString(sum[:])
	q.Files.ArtifactSize = int64(len(raw))
	setVersion(s, &q)
	input := PrepareRequest{Files: q.Files, Program: projectwrapper.Program{Executable: "app.exe", WorkingDirectory: ".", Arguments: []string{"--serve"}, Environment: []string{"SECRET=never-persist-this-value"}, MaxProcesses: 8}, Health: q.Desired.Health}
	return s, input, raw, jobs, &memoryPreparation{}, &fakePreparation{s: s, q: q}
}

func TestPreparationReadyExecuteAndNextVersion(t *testing.T) {
	s, q, data, jobs, store, d := prepareFixture(t)
	ctx := context.Background()
	ready, e := prepare(ctx, s, q, data, jobs, store, d, allow)
	if e != nil || ready.Validate(s) != nil {
		t.Fatal(ready, e)
	}
	if strings.Contains(string(store.raw), "never-persist-this-value") || strings.Contains(string(store.raw), "--serve") {
		t.Fatal("application values leaked into preparation journal")
	}
	p, e := store.loadPreparation()
	if e != nil || preparationAllowsExecution(p, ready) != nil {
		t.Fatal(p, e)
	}
	wrong := ready
	wrong.Desired.Health.Port++
	if !errors.Is(preparationAllowsExecution(p, wrong), ErrConflict) {
		t.Fatal("prepared version substitution")
	}
	count := len(d.calls)
	if _, e = prepare(ctx, s, q, data, jobs, store, d, allow); e != nil || len(d.calls) != count+1 || d.calls[len(d.calls)-1] != "verify" {
		t.Fatal("preparation replay wrote files", e, d.calls)
	}
	changed := q
	changed.Program.Arguments = []string{"--other"}
	if _, e = prepare(ctx, s, changed, data, jobs, store, d, allow); !errors.Is(e, ErrConflict) {
		t.Fatal("changed program accepted", e)
	}
	second := next(s, ready)
	second.Files.ArtifactSHA256 = q.Files.ArtifactSHA256
	setVersion(s, &second)
	nextInput := q
	nextInput.Files = second.Files
	if _, e = prepare(ctx, s, nextInput, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) {
		t.Fatal("overwrote unconsumed preparation", e)
	}
	result, e := apply(ctx, s, ready, jobs, &fakeDriver{}, allow)
	if e != nil || result.State != projectrunner.Succeeded {
		t.Fatal(result, e)
	}
	d.q = second
	if _, e = prepare(ctx, s, nextInput, data, jobs, store, d, allow); e != nil {
		t.Fatal("next preparation after terminal execution", e)
	}
}

func TestPreparationUncertainStagesBlockReplay(t *testing.T) {
	for _, stage := range []string{"stage", "publish", "configure"} {
		t.Run(stage, func(t *testing.T) {
			s, q, data, jobs, store, d := prepareFixture(t)
			d.fail = stage
			if _, e := prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) {
				t.Fatal(e)
			}
			p, e := store.loadPreparation()
			if e != nil || p.State != "unknown" || p.validate(s) != nil {
				t.Fatal(p, e)
			}
			count := len(d.calls)
			if _, e = prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != count {
				t.Fatal("replayed unknown preparation", e, d.calls)
			}
			if !errors.Is(preparationAllowsExecution(p, d.q), ErrUnknown) {
				t.Fatal("unknown preparation allowed service mutation")
			}
		})
	}
}

func TestPreparationWritesAndRevocationFenceSideEffects(t *testing.T) {
	for point := 1; point <= 4; point++ {
		t.Run(string(rune('A'+point-1)), func(t *testing.T) {
			s, q, data, jobs, store, d := prepareFixture(t)
			store.failAt = point
			if _, e := prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) {
				t.Fatal(e)
			}
			if point == 1 && len(d.calls) != 1 {
				t.Fatal("staged before durable admission", d.calls)
			}
			if point > 1 {
				count := len(d.calls)
				if _, e := prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrUnknown) || len(d.calls) != count {
					t.Fatal(e, d.calls)
				}
			}
		})
	}
	s, q, data, jobs, store, d := prepareFixture(t)
	revoked := false
	store.afterSave = func(Preparation) { revoked = true }
	_, e := prepare(context.Background(), s, q, data, jobs, store, d, func(context.Context) error {
		if revoked {
			return projectrunner.ErrDenied
		}
		return nil
	})
	if !errors.Is(e, ErrUnknown) || !errors.Is(e, projectrunner.ErrDenied) || len(d.calls) != 1 {
		t.Fatal("continued after revocation during write", e, d.calls)
	}
}

func TestPreparationRejectsBadArchiveBeforeAdmission(t *testing.T) {
	s, q, data, jobs, store, d := prepareFixture(t)
	q.Program.Executable = "absent.exe"
	if _, e := prepare(context.Background(), s, q, data, jobs, store, d, allow); !errors.Is(e, ErrInvalid) || store.raw != nil || len(d.calls) != 0 {
		t.Fatal(e, d.calls)
	}
	q.Program.Executable = "app.exe"
	bad := []byte("not a zip")
	sum := sha256.Sum256(bad)
	q.Files.ArtifactSHA256 = hex.EncodeToString(sum[:])
	q.Files.ArtifactSize = int64(len(bad))
	if _, e := prepare(context.Background(), s, q, bad, jobs, store, d, allow); e == nil || store.raw != nil || len(d.calls) != 0 {
		t.Fatal("bad ZIP admitted", e, d.calls)
	}
}
