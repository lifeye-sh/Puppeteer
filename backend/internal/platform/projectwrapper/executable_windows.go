//go:build windows

package projectwrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/winprivate"
	"runtime"
	"strings"
)

// EnsureExecutable permits a local provisioning retry only when the bound,
// ACL-checked existing binary is byte-for-byte identical. It never overwrites.
func EnsureExecutable(ctx context.Context, root *os.Root, binding projectpublish.WindowsBinding, raw []byte, expected string) (string, error) {
	if binding.Validate() != nil || !strings.HasPrefix(binding.ReaderSID, "S-1-5-80-") {
		return "", ErrInvalid
	}
	raw = bytes.Clone(raw)
	if err := validateExecutable(raw, expected, runtime.GOARCH); err != nil {
		return "", err
	}
	base, err := winprivate.OpenPublicationRoot(root)
	if err != nil {
		return "", err
	}
	defer base.Close()
	return ensureExecutable(ctx, base, binding, raw)
}
func ensureExecutable(ctx context.Context, base *winprivate.PublicationTree, binding projectpublish.WindowsBinding, raw []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	unit, err := base.OpenUnit(binding.Directory(), binding.ReaderSID)
	if err != nil {
		return "", err
	}
	defer unit.Close()
	bound, err := unit.ReadFile(".binding.json", 4096)
	if err != nil {
		return "", err
	}
	want, _ := json.Marshal(binding)
	if !bytes.Equal(bound, want) {
		return "", ErrIntegrity
	}
	existing, err := unit.ReadFile("nt-app-runner.exe", MaxExecutableBytes)
	if errors.Is(err, os.ErrNotExist) {
		return publishExecutable(ctx, base, binding, raw)
	}
	if err != nil {
		return "", err
	}
	if !bytes.Equal(existing, raw) {
		return "", ErrIntegrity
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	return filepath.Join(unit.Name(), "nt-app-runner.exe"), nil
}

// PublishExecutable provisions the fixed wrapper in an initialized unit. It
// never overwrites an installed binary or changes SCM. The caller pins the
// trusted distribution hash in local configuration, independently of app input.
func PublishExecutable(ctx context.Context, root *os.Root, binding projectpublish.WindowsBinding, raw []byte, expected string) (string, error) {
	if binding.Validate() != nil || !strings.HasPrefix(binding.ReaderSID, "S-1-5-80-") || len(raw) == 0 || len(raw) > MaxExecutableBytes {
		return "", ErrInvalid
	}
	raw = bytes.Clone(raw)
	if e := validateExecutable(raw, expected, runtime.GOARCH); e != nil {
		return "", e
	}
	base, e := winprivate.OpenPublicationRoot(root)
	if e != nil {
		return "", e
	}
	defer base.Close()
	return publishExecutable(ctx, base, binding, raw)
}

func publishExecutable(ctx context.Context, base *winprivate.PublicationTree, binding projectpublish.WindowsBinding, raw []byte) (string, error) {
	unit, e := base.OpenUnit(binding.Directory(), binding.ReaderSID)
	if e != nil {
		return "", e
	}
	defer unit.Close()
	bound, e := unit.ReadFile(".binding.json", 4096)
	if e != nil {
		return "", e
	}
	want, _ := json.Marshal(binding)
	if !bytes.Equal(bound, want) {
		return "", ErrIntegrity
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	if e = unit.CreateFile("nt-app-runner.exe", raw); e != nil {
		return "", e
	}
	return filepath.Join(unit.Name(), "nt-app-runner.exe"), nil
}
