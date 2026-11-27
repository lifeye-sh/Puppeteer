//go:build linux

package projectfilejob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// Confirm is read-only. A durable successful record alone does not prove the
// current directory: selector, symlink and complete payload must also agree.
// Interrupted writes and missing records stay unknown and are never replayed.
func Confirm(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest) (projectrunner.FileReceipt, error) {
	return confirm(ctx, root, o, q, false, nil)
}

// ConfirmApplied may only complete the local execution record after proving that
// the selector, consumer symlink and verified bytes ALREADY select the candidate.
// It never stages, switches, starts or retries a deployment.
func ConfirmApplied(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest) (projectrunner.FileReceipt, error) {
	return confirm(ctx, root, o, q, true, nil)
}
func ConfirmCompose(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, client *projectcompose.Client, completeRecord bool) (projectrunner.FileReceipt, error) {
	if client == nil || q.Compose == nil {
		return projectrunner.FileReceipt{}, ErrScope
	}
	return confirm(ctx, root, o, q, completeRecord, client)
}

func confirm(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, completeRecord bool, runner composeRunner) (projectrunner.FileReceipt, error) {
	var out projectrunner.FileReceipt
	digest, err := q.Digest()
	if err != nil || !o.matches(q) || (q.Compose != nil) != (runner != nil) {
		return out, ErrScope
	}
	dir, err := lock(ctx, root)
	if err != nil {
		return out, err
	}
	defer dir.Close()
	j, err := read(root, o)
	if err != nil {
		return out, err
	}
	if err = dir.Sync(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	if len(j.Records) == 0 {
		return out, ErrUnknown
	}
	r := j.Records[len(j.Records)-1]
	if r.RequestSHA256 != digest || r.Candidate == nil || (!completeRecord && !r.terminal()) {
		return out, ErrUnknown
	}
	files, err := root.OpenRoot("files")
	if err != nil {
		return out, err
	}
	defer files.Close()
	v, err := projectfiles.InspectRelease(ctx, files, o.releaseOwner())
	if err != nil {
		return out, err
	}
	if v.PendingRequestID != "" || v.Revision != q.ExpectedRevision+1 || v.Current == nil || *v.Current != *r.Candidate {
		return out, ErrConflict
	}
	if err = checkCurrent(root, v.Current); err != nil {
		return out, err
	}
	if _, err = projectfiles.Verify(ctx, files, *v.Current); err != nil {
		return out, err
	}
	if q.Compose != nil {
		if r.Phase != "activated" {
			return out, ErrUnknown
		}
		id := projectcompose.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID}
		cfg, e := readCurrentCompose(root, id, q)
		if e != nil {
			return out, e
		}
		switch r.Recovery {
		case "":
			e = runner.VerifyReady(ctx, id, q.Platform.Architecture, *cfg, q.Compose.Health)
		case "health_failed_removed":
			e = runner.VerifyAbsent(ctx, id, q.Platform.Architecture, *cfg)
		case "health_failed_rolled_back":
			prev, last, err := lastHealthyCompose(root, id, j.Records[:len(j.Records)-1])
			if err != nil || prev == nil || r.CurrentArtifactSHA256 != last.ArtifactSHA256 {
				return out, ErrUnknown
			}
			e = runner.VerifyReady(ctx, id, q.Platform.Architecture, *prev, last.Compose.Health)
		default:
			return out, ErrInvalid
		}
		if e != nil {
			return out, e
		}
	}
	if !r.terminal() {
		if err = ctx.Err(); err != nil {
			return out, err
		}
		activation, e := projectfiles.ReconcileRelease(ctx, files, o.releaseOwner(), q.Binding.RequestID)
		if e != nil {
			return out, e
		}
		if activation.Status != "applied" || activation.Revision != v.Revision || activation.Current == nil || *activation.Current != *r.Candidate {
			return out, ErrConflict
		}
		now := time.Now().UTC()
		if q.RetainVersions > 0 && r.Recovery == "" {
			r.Retention = "deferred"
		}
		r.State = projectrunner.Succeeded
		if r.Recovery != "" {
			r.State = projectrunner.Failed
		}
		r.Phase = "activated"
		r.Activation = &activation
		r.FinishedAt = nil
		r.ConfirmedAt = &now
		j.Records[len(j.Records)-1] = r
		if err = save(root, dir, j, false); err != nil {
			return out, err
		}
	}
	return r.ResultReceipt()
}
