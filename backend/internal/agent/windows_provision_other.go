//go:build !windows

package agent

import (
	"context"
	"puppeteer/backend/internal/platform/projectwindowsjob"
)

func provisionWindowsUnit(context.Context, WindowsServiceUnit, []byte) error {
	return projectwindowsjob.ErrUnsupported
}
