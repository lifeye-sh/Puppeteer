//go:build windows

package projectwindowsjob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/winprivate"
	"runtime"
	"time"
)

func withPreparedExecution(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, authorize func(context.Context) error, operation string, messages ...ExecutionMessage) (Record, error) {
	if q.Validate(s) != nil || q.Preparation.Files.Platform.Architecture != runtime.GOARCH || authorize == nil {
		return Record{}, ErrInvalid
	}
	var cancel context.CancelFunc
	if operation == ExecutionStream {
		ctx, cancel = context.WithDeadline(ctx, q.Preparation.Files.Deadline)
	} else if operation == OperationStream && len(messages) == 1 {
		ctx, cancel = context.WithDeadline(ctx, messages[0].Deadline)
	} else {
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
	}
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if err := authorize(ctx); err != nil {
		return Record{}, err
	}
	tree, err := winprivate.OpenMachineTree(root)
	if err != nil {
		return Record{}, err
	}
	defer tree.Close()
	lock, err := tree.Lock(ctx, "execution.lock")
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	jobs := diskStore{tree, s}
	switch operation {
	case ExecutionStream:
		record, e := executePrepared(ctx, s, q, jobs, preparationDisk{tree, s}, nativeDriver{s}, authorize)
		if e != nil {
			return record, e
		}
		retained, e := retireVersions(ctx, s, jobs, record, windowsRetirement{root, tree, nativeDriver{s}}, authorize)
		if e != nil {
			return record, nil
		} // The application result is durable. A later healthy release retries retention.
		return retained, nil
	case OperationStream, OperationResolveStream:
		if len(messages) != 1 {
			return Record{}, ErrInvalid
		}
		return operate(ctx, s, messages[0], jobs, nativeRecovery{nativeDriver{s}}, authorize)
	case OutputStream:
		return observeOutput(ctx, s, q, jobs, authorize)
	case ExecutionRuntimeStream:
		return observeRuntime(ctx, s, q, jobs, nativeRecovery{nativeDriver{s}}, authorize)
	case ExecutionStatusStream:
		return inspectPreparedExecution(ctx, s, q, jobs, authorize)
	case ExecutionResolveStream:
		r, err := inspectPreparedExecution(ctx, s, q, jobs, authorize)
		if err != nil {
			return Record{}, err
		}
		return recoverExecution(ctx, s, r.Request.Query(), jobs, nativeRecovery{nativeDriver{s}}, authorize)
	default:
		return Record{}, ErrInvalid
	}
}
func ExecutePrepared(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, authorize func(context.Context) error) (Record, error) {
	return withPreparedExecution(ctx, root, s, q, authorize, ExecutionStream)
}
func Operate(ctx context.Context, root *os.Root, s Scope, m ExecutionMessage, guard func(context.Context) error) (Record, error) {
	if m.Type != OperationStream && m.Type != OperationResolveStream {
		return Record{}, ErrInvalid
	}
	return withPreparedExecution(ctx, root, s, m.Request, guard, m.Type, m)
}
func ReadOutput(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, guard func(context.Context) error) (Record, error) {
	return withPreparedExecution(ctx, root, s, q, guard, OutputStream)
}
func ObserveRuntime(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, authorize func(context.Context) error) (Record, error) {
	return withPreparedExecution(ctx, root, s, q, authorize, ExecutionRuntimeStream)
}
func InspectPreparedExecution(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, authorize func(context.Context) error) (Record, error) {
	return withPreparedExecution(ctx, root, s, q, authorize, ExecutionStatusStream)
}
func ResolvePreparedExecution(ctx context.Context, root *os.Root, s Scope, q PreparedExecution, authorize func(context.Context) error) (Record, error) {
	return withPreparedExecution(ctx, root, s, q, authorize, ExecutionResolveStream)
}
