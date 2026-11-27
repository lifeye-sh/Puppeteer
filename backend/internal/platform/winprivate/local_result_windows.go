//go:build windows

package winprivate

import (
	"golang.org/x/sys/windows"
	"os"
	"strings"
)

// OpenLocalResult opens a regular, single-link result under a pinned task directory.
// Each lookup is relative to an already verified handle and refuses reparse points.
func OpenLocalResult(dir *os.File, name string) (*os.File, windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	var child *os.File
	parent := windows.Handle(dir.Fd())
	parts := strings.Split(name, "/")
	for i, part := range parts {
		if !treeName(part) {
			if child != nil {
				child.Close()
			}
			return nil, info, ErrUnsafe
		}
		directory := i+1 < len(parts)
		h, err := openAt(parent, part, windows.FILE_GENERIC_READ, windows.FILE_OPEN, directory, nil)
		if child != nil {
			child.Close()
		}
		if err != nil {
			return nil, info, err
		}
		child = os.NewFile(uintptr(h), part)
		info, err = inspect(h, directory)
		if err != nil {
			child.Close()
			return nil, info, err
		}
		parent = h
	}
	return child, info, nil
}

// PublishLocalResult uses a relative, non-replacing rename in the opened archive directory.
func PublishLocalResult(dir *os.File, pending, final string) error {
	if !treeName(pending) || !treeName(final) {
		return ErrUnsafe
	}
	h, err := openAt(windows.Handle(dir.Fd()), pending, windows.FILE_READ_ATTRIBUTES|windows.DELETE|windows.READ_CONTROL, windows.FILE_OPEN, false, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	if _, err = inspect(h, false); err != nil {
		return err
	}
	sid, err := currentSID()
	if err != nil {
		return err
	}
	if err = privateACL(h, sid); err != nil {
		return err
	}
	return renameTreeHandle(h, windows.Handle(dir.Fd()), final)
}

func (t *MachineTree) NewLocalResultFile(name string) (*os.File, error) {
	if t == nil || t.file == nil || !treeName(name) {
		return nil, ErrUnsafe
	}
	return writeNew(windows.Handle(t.file.Fd()), name, t.sid, nil)
}
