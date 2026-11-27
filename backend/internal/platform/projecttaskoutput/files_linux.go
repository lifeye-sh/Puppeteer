//go:build linux

package projecttaskoutput

import (
	"context"

	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

type identity struct {
	device, inode uint64
}

type fileState struct {
	identity
	size         int64
	mtime, ctime unix.Timespec
}

func directory(root *os.Root) (*os.File, identity, error) {
	if root == nil {
		return nil, identity{}, errors.New("missing task working directory")
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, identity{}, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(dir.Fd()), &st); err != nil {
		dir.Close()
		return nil, identity{}, err
	}
	return dir, identity{device: uint64(st.Dev), inode: uint64(st.Ino)}, nil
}

func regularState(file *os.File) (fileState, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return fileState{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size < 0 {
		return fileState{}, errors.New("expected a singly linked regular result file")
	}
	return fileState{identity{uint64(st.Dev), uint64(st.Ino)}, st.Size, st.Mtim, st.Ctim}, nil
}

// Pin the final inode without opening it for I/O. openat2 constrains every
// component in a single kernel path walk, including bind mounts and symlinks.
// ENOENT (including an absent parent) is the only ordinary missing result.
func pin(dir *os.File, path string) (*os.File, *fileState, error) {
	fd, err := unix.Openat2(int(dir.Fd()), path, &unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC | unix.O_NOFOLLOW,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS,
	})
	if errors.Is(err, unix.ENOENT) {
		return nil, nil, nil
	}
	if errors.Is(err, unix.ENOSYS) {
		return nil, nil, ErrUnsupported
	}
	if err != nil {
		return nil, nil, fmt.Errorf("resolve %q: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), path)
	st, err := regularState(f)
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%q: %w", path, err)
	}
	return f, &st, nil
}

func readResult(ctx context.Context, dir *os.File, name string, remaining int64) (*fileState, []byte, error) {
	pinned, initial, err := pin(dir, name)
	if err != nil || pinned == nil {
		return nil, nil, err
	}
	defer pinned.Close()
	if initial.size > MaxFileBytes || initial.size > remaining {
		return nil, nil, fmt.Errorf("result %q exceeds the archive byte limit", name)
	}
	// Reopen the inspected inode, never the mutable task-supplied pathname.
	in, err := os.Open("/proc/self/fd/" + strconv.Itoa(int(pinned.Fd())))
	if err != nil {
		return nil, nil, err
	}
	defer in.Close()
	stream := &cancellableReader{ctx, in}
	data := make([]byte, int(initial.size))
	if _, err := io.ReadFull(stream, data); err != nil {
		return nil, nil, err
	}
	var extra [1]byte
	if _, err := stream.Read(extra[:]); err != io.EOF {
		if err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("result %q contains more bytes than reported", name)
	}
	// Check both the open file and the name again: a rename can replace the
	// path while the descriptor still refers to the original stable contents.
	after, err := regularState(in)
	if err != nil {
		return nil, nil, err
	}
	if after != *initial {
		return nil, nil, fmt.Errorf("result %q changed during collection", name)
	}
	if err := namedState(dir, name, *initial); err != nil {
		return nil, nil, err
	}
	return initial, data, nil
}
