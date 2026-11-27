//go:build !linux

package projectsystemd

import (
	"context"
	"os"
)

func InitOperations(context.Context, *os.Root, Identity) (OperationView, error) {
	return OperationView{}, ErrUnsupported
}
func InspectOperations(context.Context, *os.Root, Identity) (OperationView, error) {
	return OperationView{}, ErrUnsupported
}
func ExecuteRecorded(context.Context, *os.Root, Identity, OperationRequest) (OperationRecord, error) {
	return OperationRecord{}, ErrUnsupported
}
