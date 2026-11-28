//go:build windows

package agent

import (
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func configTestDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := winprivate.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}
