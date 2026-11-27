//go:build !linux

package projectfilejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectrunner"
)

func Init(context.Context, *os.Root, Owner) (View, error)    { return View{}, ErrUnsupported }
func Inspect(context.Context, *os.Root, Owner) (View, error) { return View{}, ErrUnsupported }
func Confirm(context.Context, *os.Root, Owner, projectrunner.FileRequest) (projectrunner.FileReceipt, error) {
	return projectrunner.FileReceipt{}, ErrUnsupported
}
func ConfirmApplied(context.Context, *os.Root, Owner, projectrunner.FileRequest) (projectrunner.FileReceipt, error) {
	return projectrunner.FileReceipt{}, ErrUnsupported
}
func Execute(context.Context, *os.Root, Owner, projectrunner.FileRequest, projectrunner.FileGrant, []byte) (Record, error) {
	return Record{}, ErrUnsupported
}

func ExecuteRelease(context.Context, *os.Root, Owner, projectrunner.FileRequest, projectrunner.FileGrant, []byte, *projectcompose.Client) (Record, error) {
	return Record{}, ErrUnsupported
}
func ConfirmCompose(context.Context, *os.Root, Owner, projectrunner.FileRequest, *projectcompose.Client, bool) (projectrunner.FileReceipt, error) {
	return projectrunner.FileReceipt{}, ErrUnsupported
}

func RunComposeOperation(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, op projectrunner.FileOperation, client *projectcompose.Client, resolve bool) (projectrunner.FileOperationResult, error) {
	return projectrunner.FileOperationResult{}, ErrUnsupported
}
func InspectComposeRuntime(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, client *projectcompose.Client) (projectrunner.FileReceipt, string, error) {
	return projectrunner.FileReceipt{}, "", ErrUnsupported
}
