package projectservicejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectrunner"
)

// ConfirmOperation never repeats a service mutation. Only the latest durable
// terminal operation can be confirmed against the current owned installation.
func ConfirmOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest) (OperationRecord, error) {
	return confirmOperation(ctx, root, s, q, nativeDriver{})
}
func confirmOperation(ctx context.Context, root *os.Root, s Scope, q OperationRequest, d operationDriver) (out OperationRecord, err error) {
	digest, e := q.Digest(s)
	if e != nil {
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
	if len(j.Operations) == 0 || len(j.Records) == 0 || j.Epoch != q.Binding.LeaseEpoch || j.Revision != q.SourceRevision {
		return out, ErrConflict
	}
	out = j.Operations[len(j.Operations)-1]
	if out.RequestSHA256 != digest || out.State != projectrunner.Succeeded && out.State != projectrunner.Failed {
		return OperationRecord{}, ErrUnknown
	}
	source := j.Records[len(j.Records)-1]
	if source.Current == nil || source.Installed == nil || source.Current.Definition != source.Installed.Definition {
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
	if before.Job != "" || before.NeedDaemonReload || before.ControlPID != 0 || before.ActiveState != out.ActiveState || before.MainPID != out.MainPID {
		return OperationRecord{}, ErrConflict
	}
	if out.State == projectrunner.Succeeded && q.Action != "stop" {
		if e = d.Health(ctx, current); e != nil {
			return OperationRecord{}, e
		}
	}
	after, e := d.Inspect(ctx, current.Definition)
	if e != nil {
		return OperationRecord{}, e
	}
	if after.Job != "" || after.NeedDaemonReload || after.ControlPID != 0 || after.ActiveState != before.ActiveState || after.MainPID != before.MainPID || after.InvocationID != before.InvocationID || after.UnitFileState != before.UnitFileState {
		return OperationRecord{}, ErrConflict
	}
	return out, ctx.Err()
}
