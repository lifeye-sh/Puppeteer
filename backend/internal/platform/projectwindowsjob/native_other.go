//go:build !windows

package projectwindowsjob

import (
	"context"
	"os"
)

func Init(context.Context, *os.Root, Scope) (View, error)    { return View{}, ErrUnsupported }
func Inspect(context.Context, *os.Root, Scope) (View, error) { return View{}, ErrUnsupported }
func Execute(context.Context, *os.Root, Scope, Request, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func Prepare(context.Context, *os.Root, Scope, PrepareRequest, []byte, func(context.Context) error) (Request, error) {
	return Request{}, ErrUnsupported
}
func InspectPreparation(context.Context, *os.Root, Scope, PreparationQuery, func(context.Context) error) (PreparationStatus, error) {
	return PreparationStatus{}, ErrUnsupported
}
func AbandonPreparation(context.Context, *os.Root, Scope, PreparationQuery, func(context.Context) error) (PreparationStatus, error) {
	return PreparationStatus{}, ErrUnsupported
}
func ResolveInterruptedExecution(context.Context, *os.Root, Scope, ExecutionQuery, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func ExecutePrepared(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func Operate(context.Context, *os.Root, Scope, ExecutionMessage, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func ReadOutput(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func ObserveRuntime(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func InspectPreparedExecution(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
func ResolvePreparedExecution(context.Context, *os.Root, Scope, PreparedExecution, func(context.Context) error) (Record, error) {
	return Record{}, ErrUnsupported
}
