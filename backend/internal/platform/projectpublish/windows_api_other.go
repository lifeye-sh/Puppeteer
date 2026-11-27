//go:build !windows

package projectpublish

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectfiles"
)

func InitWindows(context.Context, *os.Root, WindowsBinding) error { return ErrUnsupported }
func PublishWindows(context.Context, *os.Root, *os.Root, WindowsBinding, projectfiles.Receipt) (WindowsReceipt, error) {
	return WindowsReceipt{}, ErrUnsupported
}
func VerifyWindows(context.Context, *os.Root, WindowsReceipt) (projectfiles.Manifest, error) {
	return projectfiles.Manifest{}, ErrUnsupported
}
