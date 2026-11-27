//go:build windows

package projectiisjob

import (
	"bytes"
	"context"
	"encoding/json"
	"os"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
)

// Called under the deployment lock after verifying the new site and its payload.
// Preserve the current rollback point even when the configured retention is one.
func prune(ctx context.Context, root, public *os.Root, j *state, q projectrunner.FileRequest, save recorder) string {
	if q.RetainVersions == 0 {
		return ""
	}
	for {
		if j.Retiring == nil {
			var next installed
			switch {
			case len(j.FailedCandidates) > 0:
				next = j.FailedCandidates[0]
			case len(j.History) > max(0, q.RetainVersions-2):
				next = j.History[0]
			default:
				return "complete"
			}
			if !j.mayRemove(next) {
				return "deferred"
			}
			if _, e := projectpublish.VerifyWindows(ctx, public, next.Publication); e != nil {
				return "deferred"
			}
			if _, e := projectfiles.Verify(ctx, root, next.Publication.Source); e != nil {
				return "deferred"
			}
			j.Retiring = &next
		}
		// Persist the exact verified receipt before deleting either tree. A crash
		// after one deletion can resume without requiring the missing tree.
		if e := save(*j); e != nil {
			return "deferred"
		}
		v := *j.Retiring
		if !j.mayRemove(v) || removeRetired(ctx, root, public, v.Publication) != nil {
			return "deferred"
		}
		id := v.Publication.Source.AttemptID
		if len(j.FailedCandidates) > 0 && j.FailedCandidates[0].Publication.Source.AttemptID == id {
			j.FailedCandidates = j.FailedCandidates[1:]
		} else if len(j.History) > 0 && j.History[0].Publication.Source.AttemptID == id {
			j.History = j.History[1:]
		} else {
			return "deferred"
		}
		j.Retiring = nil
		if e := save(*j); e != nil {
			return "deferred"
		}
	}
}

func (j state) mayRemove(v installed) bool {
	id := v.Publication.Source.AttemptID
	return j.Candidate != nil && j.Candidate.Publication.Binding == v.Publication.Binding && id != j.Candidate.Publication.Source.AttemptID && (j.Current == nil || id != j.Current.Publication.Source.AttemptID)
}

func removeRetired(ctx context.Context, root, public *os.Root, v projectpublish.WindowsReceipt) error {
	base, e := winprivate.OpenPublicationRoot(public)
	if e != nil {
		return e
	}
	defer base.Close()
	unit, e := base.OpenUnit(v.Binding.Directory(), v.Binding.ReaderSID)
	if e != nil {
		return e
	}
	defer unit.Close()
	binding, e := unit.ReadFile(".binding.json", 4096)
	if e != nil {
		return e
	}
	want, _ := json.Marshal(v.Binding)
	if !bytes.Equal(want, binding) {
		return ErrConflict
	}
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return e
	}
	defer tree.Close()
	if e = unit.RemoveRetired(ctx, v.Directory()); e != nil {
		return e
	}
	if e = unit.Sync(); e != nil {
		return e
	}
	if e = tree.RemoveRetired(ctx, v.Source.Candidate()); e != nil {
		return e
	}
	return tree.Sync()
}
