//go:build windows

package projectwrapper

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/winprivate"
)

// PublishConfig is a LocalSystem-only, immutable write beside an already
// verified release. It does not add files to the immutable payload or alter SCM.
func PublishConfig(ctx context.Context, publicRoot *os.Root, c Config) (string, string, error) {
	raw, hash, e := c.Encode()
	if e != nil {
		return "", "", e
	}
	defer clear(raw)
	if _, e = projectpublish.VerifyWindows(ctx, publicRoot, c.Publication); e != nil {
		return "", "", e
	}
	base, e := winprivate.OpenPublicationRoot(publicRoot)
	if e != nil {
		return "", "", e
	}
	defer base.Close()
	unit, e := base.OpenUnit(c.Binding.Directory(), c.Binding.ReaderSID)
	if e != nil {
		return "", "", e
	}
	defer unit.Close()
	bound, e := unit.ReadFile(".binding.json", 4096)
	if e != nil {
		return "", "", e
	}
	expected, e := json.Marshal(c.Binding)
	if e != nil || !bytes.Equal(bound, expected) {
		return "", "", ErrIntegrity
	}
	name := "wrapper-" + c.Publication.Source.AttemptID + ".json"
	if e = ctx.Err(); e != nil {
		return "", "", e
	}
	if e = unit.CreateFile(name, raw); e != nil {
		return "", "", e
	}
	return filepath.Join(unit.Name(), name), hash, nil
}
