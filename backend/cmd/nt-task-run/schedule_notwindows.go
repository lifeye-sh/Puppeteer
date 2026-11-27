//go:build !windows

package main

import (
	"context"
	"io"
	"puppeteer/backend/internal/platform/projectprocess"
)

func registerWindowsSchedule(context.Context, string, string, string, int, io.Writer) error {
	return projectprocess.ErrUnsupported
}
