//go:build windows

package projectiisjob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectprocess"
	"time"

	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
)

func (j *state) source(q projectrunner.FileRequest) error {
	digest, e := q.Digest()
	if e != nil || digest != j.RequestSHA256 || q.IIS == nil || q.IIS.ScopeSHA256 != j.ScopeSHA256 || j.Candidate != nil || j.Receipt == nil || j.Receipt.Validate(q) != nil || j.Receipt.Revision != j.Revision {
		return ErrConflict
	}
	return nil
}

// Observe publication identity and actual site/pool state under the release
// journal lock. A stopped site is a valid observation after a maintenance stop.
func observe(ctx context.Context, root *os.Root, s projectiis.Scope, j *state) (string, error) {
	site := siteFor(root, s, j.Current)
	result, e := projectiis.Inspect(ctx, site)
	if e != nil {
		return "", e
	}
	stopped := result.SiteState == "Stopped" && result.PoolState == "Stopped"
	if j.Current == nil {
		if stopped && j.Receipt.Reason == "health_failed_removed" {
			return "removed", nil
		}
		return "", ErrConflict
	}
	public, e := os.OpenRoot(s.Site.PhysicalPath)
	if e != nil {
		return "", e
	}
	defer public.Close()
	if _, e = projectpublish.VerifyWindows(ctx, public, j.Current.Publication); e != nil {
		return "", e
	}
	sid, e := projectiis.ApplicationSID(ctx, site)
	if e != nil || sid != j.Current.Publication.Binding.ReaderSID || result.UsesVirtualDirectoryCredentials || s.Mode == "iis-static" && !result.PoolReadsAnonymousContent() {
		return "", ErrConflict
	}
	if stopped {
		return "stopped", nil
	}
	if result.PoolState != "Started" || result.SiteState != "Started" {
		return "", ErrConflict
	}
	if e = healthy(ctx, s, j.Current.Health); e != nil {
		if ctx.Err() == nil && errors.Is(e, projectprocess.ErrHealth) {
			return "unhealthy", nil
		}
		return "", e
	}
	if j.Receipt.State == projectrunner.Failed {
		return "previous_healthy", nil
	}
	return "healthy", nil
}

func InspectRuntime(ctx context.Context, root *os.Root, o projectfilejob.Owner, s projectiis.Scope, q projectrunner.FileRequest) (out projectrunner.FileReceipt, status string, err error) {
	err = withState(ctx, root, o, s, false, func(j *state, _ recorder) error {
		if e := j.source(q); e != nil {
			return e
		}
		observed, e := observe(ctx, root, s, j)
		if e != nil {
			return e
		}
		out, status = *j.Receipt, observed
		return nil
	})
	return
}

func Operate(ctx context.Context, root *os.Root, o projectfilejob.Owner, s projectiis.Scope, q projectrunner.FileRequest, op projectrunner.FileOperation, resolve bool) (out projectrunner.FileOperationResult, err error) {
	if op.Validate(q) != nil {
		return out, ErrConflict
	}
	err = withState(ctx, root, o, s, false, func(j *state, save recorder) error {
		if e := j.source(q); e != nil || j.Current == nil {
			return ErrConflict
		}
		now := time.Now().UTC()
		if !resolve && (now.Before(op.IssuedAt) || !now.Before(op.Deadline)) || resolve && now.Before(op.Deadline) {
			return ErrConflict
		}
		existing := j.Operation != nil && j.Operation.Request.ID == op.ID
		if existing {
			prev := j.Operation.Request
			if prev.ActorID != op.ActorID || prev.Action != op.Action || prev.LeaseEpoch != op.LeaseEpoch || !prev.IssuedAt.Equal(op.IssuedAt) || !prev.Deadline.Equal(op.Deadline) || j.Operation.SourceSHA256 != j.RequestSHA256 {
				return ErrConflict
			}
			if j.Operation.Result != nil {
				if j.Operation.Result.Validate(q, op) != nil {
					return ErrConflict
				}
				out = *j.Operation.Result
				return nil
			}
			if !resolve {
				return ErrConflict
			}
		} else if op.LeaseEpoch <= j.Epoch || j.Operation != nil && j.Operation.Result == nil {
			return ErrConflict
		}
		finish := func(status, reason string) error {
			out = projectrunner.FileOperationResult{ID: op.ID, SourceSHA256: j.RequestSHA256, Action: op.Action, State: status, Reason: reason, LeaseEpoch: op.LeaseEpoch, ObservedAt: time.Now().UTC()}
			if e := out.Validate(q, op); e != nil {
				return e
			}
			j.Operation.Result = &out
			return save(*j)
		}
		if resolve && !existing {
			// The lock excludes concurrent applications. Fence the expired request
			// before acknowledging that it was never admitted.
			j.Operation = &siteOperation{Request: op, SourceSHA256: j.RequestSHA256}
			j.Epoch = op.LeaseEpoch
			return finish("failed", "operation_not_applied")
		}
		before, e := observe(ctx, root, s, j)
		if e != nil {
			return e
		}
		if resolve {
			running := before == "healthy" || before == "previous_healthy"
			if op.Action == "stop" && before == "stopped" || running && (op.Action == "start" || op.Action == "restart" && j.Operation.StopObserved) {
				return finish("succeeded", "")
			}
			return ErrConflict
		}
		if !time.Now().UTC().Before(op.Deadline) {
			return ErrConflict
		}
		j.Epoch = op.LeaseEpoch
		j.Operation = &siteOperation{Request: op, SourceSHA256: j.RequestSHA256}
		if e = save(*j); e != nil {
			return e
		}
		site := siteFor(root, s, j.Current)
		if op.Action == "restart" || op.Action == "stop" {
			stop := projectiis.Stop
			if op.Action == "restart" {
				stop = projectiis.StopForActivation
			}
			if _, e = stop(ctx, site); e != nil {
				return e
			}
			if op.Action == "restart" {
				// Both the dedicated site and pool reached Stopped before Start.
				// A later healthy worker consequently belongs to a new invocation.
				j.Operation.StopObserved = true
				if e = save(*j); e != nil {
					return e
				}
			}
		}
		if op.Action != "stop" {
			if _, e = projectiis.Start(ctx, site); e != nil {
				return e
			}
		}
		after, e := observe(ctx, root, s, j)
		if e != nil {
			return e
		}
		if after == "unhealthy" || (op.Action == "stop") != (after == "stopped") {
			return ErrConflict
		}
		return finish("succeeded", "")
	})
	return
}
