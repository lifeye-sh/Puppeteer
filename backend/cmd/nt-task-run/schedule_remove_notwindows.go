//go:build !windows

package main

import (
	"context"
	"io"
	"puppeteer/backend/internal/platform/projectprocess"
)

func removeWindowsSchedule(context.Context, string, string, string, io.Writer) error {
	return projectprocess.ErrUnsupported
}
