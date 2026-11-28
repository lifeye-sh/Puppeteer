//go:build windows

package main

import (
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
	"testing"
)

func TestWindowsCredentialIO(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := winprivate.CreateDirectory(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent.json")
	if err := createPrivate(path, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	if err := createPrivate(path, []byte("overwrite")); err == nil {
		t.Fatal("enrollment overwrote config")
	}
	raw, err := readPrivate(path)
	if err != nil || string(raw) != "secret" {
		t.Fatal("private read", err)
	}
	unsafe := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(unsafe, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivate(unsafe); err == nil {
		t.Fatal("POSIX mode accepted as Windows ACL")
	}
}
