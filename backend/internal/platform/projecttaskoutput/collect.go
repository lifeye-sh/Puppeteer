//go:build linux || windows

package projecttaskoutput

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

type requiredFile struct {
	path   string
	before *fileState
	digest [sha256.Size]byte
}

// Baseline binds the pre-run file state to a particular working directory.
type Baseline struct {
	root  identity
	files []requiredFile
}

func Prepare(root *os.Root, required []string) (*Baseline, error) {
	if !ValidNames(required) {
		return nil, errors.New("invalid result paths: use distinct regular file names and consistent casing for shared directories")
	}
	dir, id, err := directory(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	b := &Baseline{root: id}
	remaining := int64(MaxTotalBytes)
	for _, path := range required {
		st, data, err := readResult(context.Background(), dir, path, remaining)
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(data))
		b.files = append(b.files, requiredFile{path, st, sha256.Sum256(data)})
	}
	return b, nil
}

// Collect writes completed, changed regular files into an unpublished ZIP.
// The caller must discard the entire ZIP on any error, including a close
// error from the ZIP writer itself.
func (b *Baseline) Collect(ctx context.Context, z *zip.Writer, root *os.Root) (files []File, missing, stale []string, err error) {
	if b == nil || z == nil {
		return nil, nil, nil, errors.New("missing task result baseline or archive")
	}
	dir, id, err := directory(root)
	if err != nil {
		return nil, nil, nil, err
	}
	defer dir.Close()
	if id != b.root {
		return nil, nil, nil, errors.New("task working directory changed")
	}
	remaining := int64(MaxTotalBytes)
	for _, wanted := range b.files {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		st, data, err := readResult(ctx, dir, wanted.path, remaining)
		if err != nil {
			return nil, nil, nil, err
		}
		if st == nil {
			missing = append(missing, wanted.path)
			continue
		}
		remaining -= int64(len(data))
		digest := sha256.Sum256(data)
		// Coarse filesystem clocks can leave both timestamps unchanged
		// when a fast task rewrites the same number of bytes in place.
		// A metadata-only change such as chmod changes ctime but doesn't
		// generate task output. Use ctime separately for read stability.
		if wanted.before != nil && st.identity == wanted.before.identity && st.mtime == wanted.before.mtime && digest == wanted.digest {
			stale = append(stale, wanted.path)
			continue
		}
		out, err := z.CreateHeader(&zip.FileHeader{Name: "results/" + wanted.path, Method: zip.Store})
		if err != nil {
			return nil, nil, nil, err
		}
		if _, err = out.Write(data); err != nil {
			return nil, nil, nil, err
		}
		if err := namedState(dir, wanted.path, *st); err != nil {
			return nil, nil, nil, err
		}
		files = append(files, File{wanted.path, st.size, hex.EncodeToString(digest[:])})
	}
	return files, missing, stale, ctx.Err()
}

func namedState(dir *os.File, name string, expected fileState) error {
	f, named, err := pin(dir, name)
	if err != nil {
		return err
	}
	if f != nil {
		f.Close()
	}
	if named == nil || *named != expected {
		return fmt.Errorf("result %q changed during collection", name)
	}
	return nil
}

type cancellableReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *cancellableReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
