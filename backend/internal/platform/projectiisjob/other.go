//go:build !windows

package projectiisjob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectrunner"
)

func Operate(context.Context, *os.Root, projectfilejob.Owner, projectiis.Scope, projectrunner.FileRequest, projectrunner.FileOperation, bool) (projectrunner.FileOperationResult, error) {
	return projectrunner.FileOperationResult{}, projectiis.ErrUnsupported
}
func InspectRuntime(context.Context, *os.Root, projectfilejob.Owner, projectiis.Scope, projectrunner.FileRequest) (projectrunner.FileReceipt, string, error) {
	return projectrunner.FileReceipt{}, "", projectiis.ErrUnsupported
}

func Check(context.Context, *os.Root, projectfilejob.Owner, projectiis.Scope, bool) error {
	return projectiis.ErrUnsupported
}
func Execute(context.Context, *os.Root, projectfilejob.Owner, projectiis.Scope, projectrunner.FileRequest, projectrunner.FileGrant, []byte) (projectrunner.FileReceipt, error) {
	return projectrunner.FileReceipt{}, projectiis.ErrUnsupported
}
func Confirm(context.Context, *os.Root, projectfilejob.Owner, projectiis.Scope, projectrunner.FileRequest, bool) (projectrunner.FileReceipt, error) {
	return projectrunner.FileReceipt{}, projectiis.ErrUnsupported
}
