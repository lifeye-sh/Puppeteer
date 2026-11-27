//go:build windows

package main

import (
	"context"
	"errors"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsProvisionCommandCancellationAndIdentity(t *testing.T) {
	for _, path := range []string{`relative.exe`, `C:wrapper.exe`, `\\host\share\wrapper.exe`, `\\?\C:\wrapper.exe`, `C:\pdr\..\wrapper.exe`} {
		if windowsProvisionPath(path) {
			t.Fatal("nonlocal/noncanonical path", path)
		}
	}
	if !windowsProvisionPath(`C:\PDR\wrapper.exe`) {
		t.Fatal("canonical local path rejected")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := provisionWindowsFromFiles(ctx, "missing", "missing"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if winprivate.RequireLocalSystem() != nil {
		if err := provisionWindowsFromFiles(context.Background(), "missing", "missing"); !errors.Is(err, winprivate.ErrServiceIdentity) {
			t.Fatal("command bypassed identity gate", err)
		}
	}
}
