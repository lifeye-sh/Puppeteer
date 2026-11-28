//go:build !linux && !windows

package projectfiles

import (
	"context"
	"os"
)

func InitRelease(context.Context, *os.Root, ReleaseOwner) (ReleaseView, error) {
	return ReleaseView{}, ErrUnsupported
}
func InspectRelease(context.Context, *os.Root, ReleaseOwner) (ReleaseView, error) {
	return ReleaseView{}, ErrUnsupported
}
func SwitchRelease(context.Context, *os.Root, SwitchRequest) (SwitchResult, error) {
	return SwitchResult{}, ErrUnsupported
}
func ReconcileRelease(context.Context, *os.Root, ReleaseOwner, string) (SwitchResult, error) {
	return SwitchResult{}, ErrUnsupported
}
func OpenCurrent(context.Context, *os.Root, ReleaseOwner) (*os.Root, ReleaseView, error) {
	return nil, ReleaseView{}, ErrUnsupported
}
