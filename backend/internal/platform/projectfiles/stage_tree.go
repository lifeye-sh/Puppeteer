package projectfiles

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"puppeteer/backend/internal/platform/artifactzip"
)

// candidateTree implementations must anchor each single-component operation to
// a verified private directory handle, reject links, and flush mutations. This
// contract does not grant applications access or activate a release.
type candidateTree interface {
	Close() error
	OpenDirectory(string) (candidateTree, error)
	CreateDirectory(string) (candidateTree, error)
	CreateFile(string, []byte) error
	ReadFile(string, int64) ([]byte, error)
	Names(int) ([]string, error)
	RenameDirectory(string, string) error // MUST NOT replace an existing target.
}

func treeHash(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func treeDirectory(root candidateTree, name string, create bool) (candidateTree, error) {
	current, err := root.OpenDirectory("payload")
	if err != nil {
		return nil, err
	}
	if name == "." {
		return current, nil
	}
	for _, part := range strings.Split(name, "/") {
		next, e := current.OpenDirectory(part)
		if create && errors.Is(e, fs.ErrNotExist) {
			next, e = current.CreateDirectory(part)
		}
		closeErr := current.Close()
		if e != nil {
			return nil, e
		}
		if closeErr != nil {
			next.Close()
			return nil, closeErr
		}
		current = next
	}
	return current, nil
}

// stageTree retains an interrupted private pending directory as evidence. A
// caller may never resume/overwrite it with the same attempt ID. The complete
// archive is checked before creating it; a pending tree is never publishable.
func stageTree(ctx context.Context, root candidateTree, in Input, data []byte) (Receipt, error) {
	if !in.valid() || len(data) == 0 || len(data) > artifactzip.MaxBytes {
		return Receipt{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, err
	}
	data = bytes.Clone(data)
	if treeHash(data) != in.ArtifactSHA256 {
		return Receipt{}, ErrIntegrity
	}
	info, err := artifactzip.Walk(ctx, data, nil)
	if err != nil {
		return Receipt{}, err
	}
	pending, ready := "pending-"+in.AttemptID, "stage-"+in.AttemptID
	if old, e := root.OpenDirectory(ready); e == nil {
		old.Close()
		return Receipt{}, ErrConflict
	} else if !errors.Is(e, fs.ErrNotExist) {
		return Receipt{}, e
	}
	stage, err := root.CreateDirectory(pending)
	if errors.Is(err, fs.ErrExist) {
		return Receipt{}, ErrConflict
	}
	if err != nil {
		return Receipt{}, err
	}
	stageOpen := true
	defer func() {
		if stageOpen {
			stage.Close()
		}
	}()
	payload, err := stage.CreateDirectory("payload")
	if err != nil {
		return Receipt{}, err
	}
	if err = payload.Close(); err != nil {
		return Receipt{}, err
	}
	manifest := Manifest{Version: 1, Input: in, Entries: []Entry{}}
	_, err = artifactzip.Walk(ctx, data, func(item artifactzip.Entry, reader io.Reader) error {
		entry := Entry{Path: item.Path, Directory: item.Directory, Size: item.Size, Mode: 0600}
		dirname := path.Dir(item.Path)
		if item.Directory {
			dirname = item.Path
			entry.Mode = 0700
		}
		dir, e := treeDirectory(stage, dirname, true)
		if e != nil {
			return e
		}
		defer dir.Close()
		if !item.Directory {
			raw, e := io.ReadAll(io.LimitReader(reader, item.Size+1))
			if e != nil {
				return e
			}
			if int64(len(raw)) != item.Size {
				return ErrIntegrity
			}
			if item.Mode.Perm()&0111 != 0 {
				entry.Mode = 0700
			}
			entry.SHA256 = treeHash(raw)
			if e = ctx.Err(); e != nil {
				return e
			}
			if e = dir.CreateFile(path.Base(item.Path), raw); e != nil {
				return e
			}
		}
		manifest.Entries = append(manifest.Entries, entry)
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	sort.Slice(manifest.Entries, func(i, j int) bool { return manifest.Entries[i].Path < manifest.Entries[j].Path })
	raw, err := json.Marshal(manifest)
	if err != nil || len(raw) > manifestLimit {
		return Receipt{}, ErrInvalid
	}
	if err = stage.CreateFile("manifest.json", raw); err != nil {
		return Receipt{}, err
	}
	// A Windows exclusive creation handle must be closed before reopening the
	// directory for its rooted, non-replacing rename.
	err = stage.Close()
	stageOpen = false
	if err != nil {
		return Receipt{}, err
	}
	if err = ctx.Err(); err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{Input: in, ManifestSHA256: treeHash(raw), ExpandedSize: info.ExpandedSize, FileCount: info.FileCount, EntryCount: info.EntryCount}
	if err = root.RenameDirectory(pending, ready); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return Receipt{}, ErrConflict
		}
		return receipt, err
	}
	return receipt, nil
}

func verifyTree(ctx context.Context, root candidateTree, receipt Receipt) (Manifest, error) {
	if !receipt.valid() {
		return Manifest{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	stage, err := root.OpenDirectory(receipt.Candidate())
	if err != nil {
		return Manifest{}, err
	}
	defer stage.Close()
	raw, err := stage.ReadFile("manifest.json", manifestLimit)
	if err != nil {
		return Manifest{}, err
	}
	if treeHash(raw) != receipt.ManifestSHA256 {
		return Manifest{}, ErrIntegrity
	}
	var manifest Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || manifest.Version != 1 || manifest.Input != receipt.Input || len(manifest.Entries) != receipt.EntryCount {
		return Manifest{}, ErrIntegrity
	}
	// Staging emits canonical JSON. Reject duplicate keys, case aliases, trailing
	// data and alternate encodings even if a caller supplied their digest.
	canonical, err := json.Marshal(manifest)
	if err != nil || !bytes.Equal(raw, canonical) {
		return Manifest{}, ErrIntegrity
	}
	expected := map[string]Entry{"payload": {Directory: true, Mode: 0700}, "manifest.json": {Size: int64(len(raw)), Mode: 0600, SHA256: receipt.ManifestSHA256}}
	var expanded int64
	files := 0
	for i, e := range manifest.Entries {
		if !artifactzip.PortableName(e.Path) || i > 0 && manifest.Entries[i-1].Path >= e.Path || e.Size < 0 || e.Size > artifactzip.MaxExpandedBytes {
			return Manifest{}, ErrIntegrity
		}
		if e.Directory {
			if e.Mode != 0700 || e.Size != 0 || e.SHA256 != "" {
				return Manifest{}, ErrIntegrity
			}
		} else {
			if e.Mode != 0600 && e.Mode != 0700 || !hashPattern.MatchString(e.SHA256) {
				return Manifest{}, ErrIntegrity
			}
			expanded += e.Size
			files++
		}
		name := "payload/" + e.Path
		if old, ok := expected[name]; ok && (!old.Directory || !e.Directory) {
			return Manifest{}, ErrIntegrity
		}
		expected[name] = e
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if old, ok := expected[parent]; ok && !old.Directory {
				return Manifest{}, ErrIntegrity
			}
			expected[parent] = Entry{Directory: true, Mode: 0700}
		}
	}
	if expanded != receipt.ExpandedSize || files != receipt.FileCount {
		return Manifest{}, ErrIntegrity
	}
	var walk func(candidateTree, string) error
	walk = func(dir candidateTree, prefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := dir.Names(len(expected) + 1)
		if err != nil {
			return err
		}
		for _, name := range names {
			if err = ctx.Err(); err != nil {
				return err
			}
			// Names itself must reject separators and nonportable components.
			if strings.ContainsAny(name, `/\`) || !artifactzip.PortableName(name) {
				return ErrIntegrity
			}
			full := prefix + name
			want, ok := expected[full]
			if !ok {
				return ErrIntegrity
			}
			delete(expected, full)
			if want.Directory {
				child, e := dir.OpenDirectory(name)
				if e != nil {
					return e
				}
				e = walk(child, full+"/")
				closeErr := child.Close()
				if e != nil {
					return e
				}
				if closeErr != nil {
					return closeErr
				}
			} else {
				raw, e := dir.ReadFile(name, max(1, want.Size))
				if e != nil {
					return e
				}
				if int64(len(raw)) != want.Size || treeHash(raw) != want.SHA256 {
					return ErrIntegrity
				}
			}
		}
		return nil
	}
	if err = walk(stage, ""); err != nil {
		return Manifest{}, err
	}
	if len(expected) != 0 {
		return Manifest{}, ErrIntegrity
	}
	return manifest, nil
}
