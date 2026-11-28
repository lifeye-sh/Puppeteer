package projectwindowsjob

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/projectrunner"
	"slices"
	"testing"
)

type retireFixture struct {
	deletes []string
	fails   bool
	checks  int
}

func (d *retireFixture) healthy(context.Context, Version) error       { return nil }
func (d *retireFixture) verifyRetired(context.Context, Version) error { d.checks++; return nil }
func (d *retireFixture) removeRetired(_ context.Context, v Version) error {
	d.deletes = append(d.deletes, versionID(v))
	if d.fails {
		return errors.New("fixture interrupted deletion")
	}
	return nil
}
func TestWindowsRetentionPreservesRollbackAndRecoversRetirement(t *testing.T) {
	s, q, j := fixture(t)
	ctx := context.Background()
	driver := &fakeDriver{}
	prune := &retireFixture{}
	ids := []string{}
	var r Record
	var e error
	for range 4 {
		q.Desired.RetainVersions = 1
		r, e = apply(ctx, s, q, j, driver, allow)
		if e != nil || r.State != projectrunner.Succeeded {
			t.Fatal(e)
		}
		ids = append(ids, versionID(r.Request.Desired))
		q = next(s, q)
	}
	prune.fails = true
	if _, e = retireVersions(ctx, s, j, r, prune, allow); e == nil {
		t.Fatal("failed removal accepted")
	}
	stored, e := j.load()
	if e != nil || stored.PendingPrune != ids[0] || len(stored.Pruned) > 0 {
		t.Fatal("missing durable intent", e)
	}
	prune.fails = false
	r, e = retireVersions(ctx, s, j, r, prune, allow)
	if e != nil || r.Retention != "complete" {
		t.Fatal("could not resume", e)
	}
	stored, e = j.load()
	if e != nil || stored.validate(s) != nil || stored.PendingPrune != "" || !slices.Equal(stored.Pruned, ids[:2]) || prune.checks != 2 {
		t.Fatal("incorrect protected set", e, stored.Pruned)
	}
	count := len(prune.deletes)
	if _, e = retireVersions(ctx, s, j, r, prune, allow); e != nil || len(prune.deletes) != count {
		t.Fatal("repeated retirement", e)
	}
}
func TestWindowsPreparationRejectsForeignModes(t *testing.T) {
	s, q, _, _, _, _ := prepareFixture(t)
	for _, mutate := range []func(*projectrunner.FileRequest){
		func(f *projectrunner.FileRequest) { f.IIS = &projectrunner.IISBinding{} }, func(f *projectrunner.FileRequest) { f.Compose = &projectrunner.ComposeBinding{} }, func(f *projectrunner.FileRequest) { f.RetainVersions = 1 },
	} {
		candidate := q
		mutate(&candidate.Files)
		if candidate.Validate(s) == nil || candidate.Query().Validate(s) == nil {
			t.Fatal("foreign mode accepted")
		}
	}
}
