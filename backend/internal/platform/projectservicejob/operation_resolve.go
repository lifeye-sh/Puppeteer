package projectservicejob

import (
	"context"
	"errors"
	"os"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectrunner"
	"time"
)

// ResolveInterruptedOperation records an interrupted attempt as failed after
// its original lease expires. It observes the owned installation; it never
// starts, stops or repeats an unfinished operation.
func ResolveInterruptedOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest, authorize func(context.Context) error) (OperationRecord, error) {
	return resolveInterruptedOperation(ctx, root, s, q, authorize, nativeDriver{})
}
func resolveInterruptedOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest, authorize func(context.Context) error, d operationDriver) (out OperationRecord, err error) {
	digest, e := q.Digest(s)
	if e != nil || authorize == nil {
		return out, ErrInvalid
	}
	guard := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if time.Now().Before(q.Deadline) {
			return ErrConflict
		}
		return authorize(ctx)
	}
	if e = guard(); e != nil {
		return out, e
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return out, e
	}
	defer dir.Close()
	j, e := read(root, s)
	if e != nil {
		return out, e
	}
	if len(j.Records) == 0 || j.Revision != q.SourceRevision {
		return out, ErrConflict
	}
	missing := j.OperationRevision == q.ExpectedRevision && j.Epoch < q.Binding.LeaseEpoch && !j.operationBlocked()
	if missing {
		out = OperationRecord{Request: q, RequestSHA256: digest, Revision: q.ExpectedRevision + 1, NotStarted: true, Steps: []Step{}}
	} else {
		if len(j.Operations) == 0 || j.Epoch != q.Binding.LeaseEpoch {
			return out, ErrConflict
		}
		out = j.Operations[len(j.Operations)-1]
		if out.RequestSHA256 != digest || out.State != projectrunner.Running && out.State != projectrunner.Unknown && out.ResolvedAt == nil {
			return OperationRecord{}, ErrConflict
		}
	}
	source := j.Records[len(j.Records)-1]
	b := source.Request.Files.Binding
	if source.State != projectrunner.Succeeded && source.State != projectrunner.Failed || source.RequestSHA256 != q.SourceSHA256 || b.RunID != q.SourceRunID || b.PlanID != q.Binding.PlanID || b.PlanSHA256 != q.Binding.PlanSHA256 || source.Request.Files.Platform != q.Platform || source.Current == nil || source.Installed == nil || source.Current.Definition != source.Installed.Definition || source.Current.Definition.SHA256 != q.DefinitionSHA256 {
		return OperationRecord{}, ErrConflict
	}
	current := *source.Current
	if e = d.Verify(ctx, s, current); e != nil {
		return OperationRecord{}, e
	}
	before, e := d.Inspect(ctx, current.Definition)
	if e != nil {
		return OperationRecord{}, e
	}
	if before.Job != "" || before.NeedDaemonReload || before.ControlPID != 0 || before.UnitFileState != "enabled" && before.UnitFileState != "disabled" {
		return OperationRecord{}, ErrConflict
	}
	health := "not_running"
	if before.ActiveState == "active" && before.MainPID > 0 {
		health = "not_configured"
		if current.Health.Kind != "none" {
			e = d.Health(ctx, current)
			if e == nil {
				health = "healthy"
			} else if errors.Is(e, projectprocess.ErrHealth) {
				health = "unhealthy"
			} else {
				return OperationRecord{}, e
			}
		}
	} else if before.ActiveState != "inactive" && before.ActiveState != "failed" || before.MainPID != 0 {
		return OperationRecord{}, ErrConflict
	}
	after, e := d.Inspect(ctx, current.Definition)
	if e != nil {
		return OperationRecord{}, e
	}
	if after.Job != "" || after.NeedDaemonReload || after.ControlPID != 0 || after.ActiveState != before.ActiveState || after.MainPID != before.MainPID || after.InvocationID != before.InvocationID || after.UnitFileState != before.UnitFileState {
		return OperationRecord{}, ErrConflict
	}
	if e = guard(); e != nil {
		return OperationRecord{}, e
	}
	if out.ResolvedAt != nil {
		if out.ActiveState != after.ActiveState || out.MainPID != after.MainPID || out.ResolutionHealth != health {
			return OperationRecord{}, ErrConflict
		}
		return out, dir.Sync()
	}
	now := time.Now().UTC()
	out.State = projectrunner.Failed
	out.Reason = "interrupted_verified"
	if out.NotStarted {
		out.Reason = "not_received_verified"
	}
	out.ResolvedAt = &now
	out.FinishedAt = &now
	out.ActiveState = after.ActiveState
	out.MainPID = after.MainPID
	out.ResolutionHealth = health
	if e = out.Validate(s, q); e != nil {
		return OperationRecord{}, e
	}
	if missing {
		j.OperationRevision++
		j.Epoch = q.Binding.LeaseEpoch
		j.Operations = append(j.Operations, out)
	} else {
		j.Operations[len(j.Operations)-1] = out
	}
	if e = save(root, dir, j, false); e != nil {
		return OperationRecord{}, errors.Join(ErrUnknown, e)
	}
	return out, nil
}
