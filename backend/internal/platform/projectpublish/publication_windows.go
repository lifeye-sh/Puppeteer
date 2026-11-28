//go:build windows

package projectpublish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"

	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/winprivate"
)

type windowsNode interface {
	close() error
	open(string) (windowsNode, error)
	read(string, int64) ([]byte, error)
	names(int) ([]string, error)
}
type privateWindowsNode struct{ tree *winprivate.MachineTree }

func (n privateWindowsNode) close() error { return n.tree.Close() }
func (n privateWindowsNode) open(name string) (windowsNode, error) {
	t, e := n.tree.OpenDirectory(name)
	if e != nil {
		return nil, e
	}
	return privateWindowsNode{t}, nil
}
func (n privateWindowsNode) read(name string, limit int64) ([]byte, error) {
	return n.tree.ReadFile(name, limit)
}
func (n privateWindowsNode) names(limit int) ([]string, error) { return n.tree.Names(limit) }

type publicWindowsNode struct{ tree *winprivate.PublicationTree }

func (n publicWindowsNode) close() error { return n.tree.Close() }
func (n publicWindowsNode) open(name string) (windowsNode, error) {
	t, e := n.tree.OpenDirectory(name)
	if e != nil {
		return nil, e
	}
	return publicWindowsNode{t}, nil
}
func (n publicWindowsNode) read(name string, limit int64) ([]byte, error) {
	return n.tree.ReadFile(name, limit)
}
func (n publicWindowsNode) names(limit int) ([]string, error) { return n.tree.Names(limit) }

func windowsError(e error) error {
	if errors.Is(e, winprivate.ErrTreeUncertain) {
		return errors.Join(ErrUncertain, e)
	}
	return e
}
func windowsJSON(node windowsNode, name string, out any) ([]byte, error) {
	raw, e := node.read(name, metadataLimit)
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(raw, out) != nil {
		return nil, ErrIntegrity
	}
	canonical, e := json.Marshal(out)
	if e != nil || !bytes.Equal(raw, canonical) {
		return nil, ErrIntegrity
	}
	return raw, nil
}
func windowsUnit(base *winprivate.PublicationTree, b WindowsBinding) (*winprivate.PublicationTree, error) {
	if e := b.Validate(); e != nil {
		return nil, e
	}
	unit, e := base.OpenUnit(b.Directory(), b.ReaderSID)
	if e != nil {
		return nil, e
	}
	var bound WindowsBinding
	if _, e = windowsJSON(publicWindowsNode{unit}, bindingFile, &bound); e != nil {
		unit.Close()
		return nil, e
	}
	if bound != b {
		unit.Close()
		return nil, ErrConflict
	}
	return unit, nil
}
func InitWindows(ctx context.Context, root *os.Root, b WindowsBinding) error {
	base, e := winprivate.OpenPublicationRoot(root)
	if e != nil {
		return e
	}
	defer base.Close()
	return initWindows(ctx, base, b)
}
func initWindows(ctx context.Context, base *winprivate.PublicationTree, b WindowsBinding) error {
	if e := b.Validate(); e != nil {
		return e
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	if unit, e := windowsUnit(base, b); e == nil {
		return unit.Close()
	} else if !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	// A ready unit missing its binding is not an empty root to adopt.
	if unit, e := base.OpenUnit(b.Directory(), b.ReaderSID); e == nil {
		unit.Close()
		return ErrConflict
	} else if !errors.Is(e, fs.ErrNotExist) {
		return e
	}
	pending := "pending-unit-" + b.Owner.UnitID
	unit, e := base.CreateUnit(pending, b.ReaderSID)
	if e != nil {
		return windowsError(e)
	}
	raw, e := json.Marshal(b)
	if e != nil {
		unit.Close()
		return e
	}
	e = unit.CreateFile(bindingFile, raw)
	closeErr := unit.Close()
	if e != nil {
		return windowsError(e)
	}
	if closeErr != nil {
		return closeErr
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return windowsError(base.RenameUnit(pending, b.Directory(), b.ReaderSID))
}
func verifyWindowsTree(ctx context.Context, node windowsNode, want map[string]projectfiles.Entry) error {
	var walk func(windowsNode, string) error
	walk = func(dir windowsNode, prefix string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		names, e := dir.names(len(want) + 1)
		if e != nil {
			return e
		}
		for _, name := range names {
			if e = ctx.Err(); e != nil {
				return e
			}
			if strings.ContainsAny(name, `\/`) || !artifactzip.PortableName(name) {
				return ErrIntegrity
			}
			key := prefix + name
			entry, ok := want[key]
			if !ok {
				return ErrIntegrity
			}
			delete(want, key)
			if entry.Directory {
				child, e := dir.open(name)
				if e != nil {
					return e
				}
				e = walk(child, key+"/")
				closeErr := child.close()
				if e != nil {
					return e
				}
				if closeErr != nil {
					return closeErr
				}
			} else {
				raw, e := dir.read(name, max(1, entry.Size))
				if e != nil {
					return e
				}
				if int64(len(raw)) != entry.Size || digest(raw) != entry.SHA256 {
					return ErrIntegrity
				}
			}
		}
		return nil
	}
	if e := walk(node, ""); e != nil {
		return e
	}
	if len(want) != 0 {
		return ErrIntegrity
	}
	return nil
}
func privateWindowsManifest(ctx context.Context, source *winprivate.MachineTree, r projectfiles.Receipt) (projectfiles.Manifest, error) {
	if !validSource(r) {
		return projectfiles.Manifest{}, ErrInvalid
	}
	var m projectfiles.Manifest
	raw, e := windowsJSON(privateWindowsNode{source}, "manifest.json", &m)
	if e != nil {
		return m, e
	}
	if digest(raw) != r.ManifestSHA256 {
		return m, ErrIntegrity
	}
	want, e := expected(m, r)
	if e != nil {
		return m, e
	}
	want["manifest.json"] = projectfiles.Entry{Size: int64(len(raw)), SHA256: r.ManifestSHA256}
	if e = verifyWindowsTree(ctx, privateWindowsNode{source}, want); e != nil {
		return projectfiles.Manifest{}, e
	}
	return m, nil
}
func windowsSourceFile(root *winprivate.MachineTree, name string, size int64) ([]byte, error) {
	dir, e := root.OpenDirectory("payload")
	if e != nil {
		return nil, e
	}
	for _, part := range strings.Split(path.Dir(name), "/") {
		if part == "." {
			continue
		}
		next, e := dir.OpenDirectory(part)
		dir.Close()
		if e != nil {
			return nil, e
		}
		dir = next
	}
	defer dir.Close()
	return dir.ReadFile(path.Base(name), max(1, size))
}
func windowsPayloadDirectory(root *winprivate.PublicationTree, name string) (*winprivate.PublicationTree, error) {
	dir, e := root.OpenDirectory("payload")
	if e != nil {
		return nil, e
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." {
			continue
		}
		next, e := dir.OpenDirectory(part)
		if errors.Is(e, fs.ErrNotExist) {
			next, e = dir.CreateDirectory(part)
		}
		dir.Close()
		if e != nil {
			return nil, e
		}
		dir = next
	}
	return dir, nil
}
func PublishWindows(ctx context.Context, publicRoot, privateRoot *os.Root, b WindowsBinding, source projectfiles.Receipt) (WindowsReceipt, error) {
	base, e := winprivate.OpenPublicationRoot(publicRoot)
	if e != nil {
		return WindowsReceipt{}, e
	}
	defer base.Close()
	private, e := winprivate.OpenMachineTree(privateRoot)
	if e != nil {
		return WindowsReceipt{}, e
	}
	defer private.Close()
	return publishWindows(ctx, base, private, b, source)
}
func publishWindows(ctx context.Context, base *winprivate.PublicationTree, private *winprivate.MachineTree, b WindowsBinding, source projectfiles.Receipt) (WindowsReceipt, error) {
	if !validSource(source) {
		return WindowsReceipt{}, ErrInvalid
	}
	if e := ctx.Err(); e != nil {
		return WindowsReceipt{}, e
	}
	unit, e := windowsUnit(base, b)
	if e != nil {
		return WindowsReceipt{}, e
	}
	defer unit.Close()
	candidate, e := private.OpenDirectory(source.Candidate())
	if e != nil {
		return WindowsReceipt{}, e
	}
	defer candidate.Close()
	m, e := privateWindowsManifest(ctx, candidate, source)
	if e != nil {
		return WindowsReceipt{}, e
	}
	manifest := windowsManifest{Version: 1, Binding: b, Source: source, Files: m}
	raw, e := json.Marshal(manifest)
	if e != nil || len(raw) > metadataLimit {
		return WindowsReceipt{}, ErrInvalid
	}
	receipt := WindowsReceipt{Binding: b, Source: source, ManifestSHA256: digest(raw)}
	if old, e := unit.OpenDirectory(receipt.Directory()); e == nil {
		old.Close()
		return WindowsReceipt{}, ErrConflict
	} else if !errors.Is(e, fs.ErrNotExist) {
		return WindowsReceipt{}, e
	}
	pendingName := "pending-" + source.AttemptID
	pending, e := unit.CreateDirectory(pendingName)
	if e != nil {
		return WindowsReceipt{}, windowsError(e)
	}
	opened := true
	defer func() {
		if opened {
			pending.Close()
		}
	}()
	payload, e := pending.CreateDirectory("payload")
	if e != nil {
		return WindowsReceipt{}, windowsError(e)
	}
	payload.Close()
	for _, entry := range m.Entries {
		if e = ctx.Err(); e != nil {
			return WindowsReceipt{}, e
		}
		dirname := path.Dir(entry.Path)
		if entry.Directory {
			dirname = entry.Path
		}
		parent, e := windowsPayloadDirectory(pending, dirname)
		if e != nil {
			return WindowsReceipt{}, windowsError(e)
		}
		if !entry.Directory {
			bytes, e := windowsSourceFile(candidate, entry.Path, entry.Size)
			if e != nil {
				parent.Close()
				return WindowsReceipt{}, e
			}
			if int64(len(bytes)) != entry.Size || digest(bytes) != entry.SHA256 {
				parent.Close()
				return WindowsReceipt{}, ErrIntegrity
			}
			if e = parent.CreateFile(path.Base(entry.Path), bytes); e != nil {
				parent.Close()
				return WindowsReceipt{}, windowsError(e)
			}
		}
		if e = parent.Close(); e != nil {
			return WindowsReceipt{}, e
		}
	}
	if e = pending.CreateFile(manifestFile, raw); e != nil {
		return WindowsReceipt{}, windowsError(e)
	}
	e = pending.Close()
	opened = false
	if e != nil {
		return WindowsReceipt{}, e
	}
	if e = ctx.Err(); e != nil {
		return WindowsReceipt{}, e
	}
	if e = unit.RenameDirectory(pendingName, receipt.Directory()); e != nil {
		return receipt, windowsError(e)
	}
	return receipt, nil
}
func VerifyWindows(ctx context.Context, root *os.Root, r WindowsReceipt) (projectfiles.Manifest, error) {
	base, e := winprivate.OpenPublicationRoot(root)
	if e != nil {
		return projectfiles.Manifest{}, e
	}
	defer base.Close()
	return verifyWindows(ctx, base, r)
}
func verifyWindows(ctx context.Context, base *winprivate.PublicationTree, r WindowsReceipt) (projectfiles.Manifest, error) {
	if !r.valid() {
		return projectfiles.Manifest{}, ErrInvalid
	}
	unit, e := windowsUnit(base, r.Binding)
	if e != nil {
		return projectfiles.Manifest{}, e
	}
	defer unit.Close()
	version, e := unit.OpenDirectory(r.Directory())
	if e != nil {
		return projectfiles.Manifest{}, e
	}
	defer version.Close()
	var m windowsManifest
	raw, e := windowsJSON(publicWindowsNode{version}, manifestFile, &m)
	if e != nil {
		return projectfiles.Manifest{}, e
	}
	if m.Version != 1 || m.Binding != r.Binding || m.Source != r.Source || digest(raw) != r.ManifestSHA256 {
		return projectfiles.Manifest{}, ErrIntegrity
	}
	want, e := expected(m.Files, m.Source)
	if e != nil {
		return projectfiles.Manifest{}, e
	}
	want[manifestFile] = projectfiles.Entry{Size: int64(len(raw)), SHA256: r.ManifestSHA256}
	if e = verifyWindowsTree(ctx, publicWindowsNode{version}, want); e != nil {
		return projectfiles.Manifest{}, e
	}
	return m.Files, nil
}
