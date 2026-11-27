//go:build windows

package projectpublish

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/winprivate"
)

func windowsPublicationFixture(t *testing.T) (*winprivate.PublicationTree, *winprivate.MachineTree, WindowsBinding, string) {
	t.Helper()
	baseDir := t.TempDir()
	publicPath := filepath.Join(baseDir, "public")
	privatePath := filepath.Join(baseDir, "private")
	if e := winprivate.CreateUserPublicationRoot(publicPath); e != nil {
		t.Fatal(e)
	}
	if e := winprivate.CreateDirectory(privatePath); e != nil {
		t.Fatal(e)
	}
	pubRoot, e := os.OpenRoot(publicPath)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { pubRoot.Close() })
	privateRoot, e := os.OpenRoot(privatePath)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { privateRoot.Close() })
	base, e := winprivate.OpenUserPublicationRoot(pubRoot)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { base.Close() })
	source, e := winprivate.OpenUserTree(privateRoot)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { source.Close() })
	binding := WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: "7143acdf-0edb-44be-a70a-f316e67919d4", UnitID: "2759c6a6-8eec-4a42-b33b-d8a5e193f799"}, ReaderSID: "S-1-5-80-123-456-789-100-200"}
	if e = winprivate.RequireLocalSystem(); e != nil {
		if e = InitWindows(context.Background(), pubRoot, binding); !errors.Is(e, winprivate.ErrServiceIdentity) {
			t.Fatal("production identity gate", e)
		}
	}
	if e = initWindows(context.Background(), base, binding); e != nil {
		t.Fatal(e)
	}
	return base, source, binding, publicPath
}
func windowsSourceFixture(t *testing.T, root *winprivate.MachineTree, id, content string) projectfiles.Receipt {
	t.Helper()
	in := projectfiles.Input{AttemptID: id, ArtifactSHA256: digest([]byte("fixture archive " + content))}
	entries := []projectfiles.Entry{{Path: "app.exe", Size: int64(len(content)), Mode: 0700, SHA256: digest([]byte(content))}, {Path: "static/index.html", Size: 4, Mode: 0600, SHA256: digest([]byte("html"))}}
	manifest := projectfiles.Manifest{Version: 1, Input: in, Entries: entries}
	raw, e := json.Marshal(manifest)
	if e != nil {
		t.Fatal(e)
	}
	receipt := projectfiles.Receipt{Input: in, ManifestSHA256: digest(raw), ExpandedSize: int64(len(content)) + 4, FileCount: 2, EntryCount: 2}
	candidate, e := root.CreateDirectory(receipt.Candidate())
	if e != nil {
		t.Fatal(e)
	}
	payload, e := candidate.CreateDirectory("payload")
	if e != nil {
		t.Fatal(e)
	}
	if e = payload.CreateFile("app.exe", []byte(content)); e != nil {
		t.Fatal(e)
	}
	static, e := payload.CreateDirectory("static")
	if e != nil {
		t.Fatal(e)
	}
	if e = static.CreateFile("index.html", []byte("html")); e != nil {
		t.Fatal(e)
	}
	static.Close()
	payload.Close()
	if e = candidate.CreateFile("manifest.json", raw); e != nil {
		t.Fatal(e)
	}
	candidate.Close()
	return receipt
}
func TestWindowsPublicationCopyAndIsolation(t *testing.T) {
	base, private, b, _ := windowsPublicationFixture(t)
	ctx := context.Background()
	r := windowsSourceFixture(t, private, "3de781dd-54c8-4053-9c39-9eeb05170b40", "version one")
	publication, e := publishWindows(ctx, base, private, b, r)
	if e != nil {
		t.Fatal(e)
	}
	if publication.Binding != b || publication.Source != r {
		t.Fatal(publication)
	}
	if _, e = verifyWindows(ctx, base, publication); e != nil {
		t.Fatal(e)
	}
	if e = initWindows(ctx, base, b); e != nil {
		t.Fatal("repeat initialization", e)
	}
	if _, e = publishWindows(ctx, base, private, b, r); !errors.Is(e, ErrConflict) {
		t.Fatal("existing publication replaced", e)
	}
	candidate, e := private.OpenDirectory(r.Candidate())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = privateWindowsManifest(ctx, candidate, r); e != nil {
		t.Fatal("private source changed", e)
	}
	candidate.Close()
	next := windowsSourceFixture(t, private, "7a348007-b75b-4c77-a68f-eec60dd0eaae", "version two")
	second, e := publishWindows(ctx, base, private, b, next)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = verifyWindows(ctx, base, second); e != nil {
		t.Fatal(e)
	}
	if _, e = verifyWindows(ctx, base, publication); e != nil {
		t.Fatal("old publication changed", e)
	}
	wrong := b
	wrong.ReaderSID = "S-1-5-82-123-456-789-100-200"
	if e = initWindows(ctx, base, wrong); e == nil {
		t.Fatal("unit rebound to another identity")
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = verifyWindows(ctx, base, publication); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestWindowsPublicationRejectsTampering(t *testing.T) {
	for _, kind := range []string{"content", "extra", "missing", "hardlink", "binding", "manifest"} {
		t.Run(kind, func(t *testing.T) {
			base, private, b, path := windowsPublicationFixture(t)
			ctx := context.Background()
			source := windowsSourceFixture(t, private, "3de781dd-54c8-4053-9c39-9eeb05170b40", "version one")
			r, e := publishWindows(ctx, base, private, b, source)
			if e != nil {
				t.Fatal(e)
			}
			unit := filepath.Join(path, b.Directory())
			version := filepath.Join(unit, r.Directory())
			app := filepath.Join(version, "payload", "app.exe")
			switch kind {
			case "content":
				e = os.WriteFile(app, []byte("tamper"), 0600)
			case "extra":
				e = os.WriteFile(filepath.Join(version, "payload", "extra.exe"), []byte("extra"), 0600)
			case "missing":
				e = os.Remove(app)
			case "hardlink":
				e = os.Link(app, filepath.Join(version, "payload", "alias.exe"))
			case "binding":
				e = os.WriteFile(filepath.Join(unit, bindingFile), []byte("{}"), 0600)
			case "manifest":
				e = os.WriteFile(filepath.Join(version, manifestFile), []byte("{}"), 0600)
			}
			if e != nil {
				t.Fatal(e)
			}
			if _, e = verifyWindows(ctx, base, r); e == nil {
				t.Fatal("tampering accepted", kind)
			}
		})
	}
}
func TestWindowsPublicationNeverAdoptsUnboundUnit(t *testing.T) {
	base, _, b, _ := windowsPublicationFixture(t)
	b.Owner.UnitID = "bb29f87b-f96f-46a4-b8bd-0640833cb248"
	unit, e := base.CreateUnit(b.Directory(), b.ReaderSID)
	if e != nil {
		t.Fatal(e)
	}
	unit.Close()
	if e = initWindows(context.Background(), base, b); !errors.Is(e, ErrConflict) {
		t.Fatal("unbound directory adopted", e)
	}
}
