//go:build !windows

package agent

import "testing"

func configTestDir(t *testing.T) string { t.Helper(); return t.TempDir() }
