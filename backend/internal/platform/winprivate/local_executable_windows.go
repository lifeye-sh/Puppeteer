//go:build windows

package winprivate

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
)

// Hold the entire local path without delete sharing through CreateProcess.
// The leaf also denies writers, binding the digest to the executable launched.
func PinRegisteredExecutable(path string) (*os.File, func(), error) {
	canonical, err := localPath(path)
	if err != nil {
		return nil, nil, err
	}
	current := canonical[:3]
	drive, _ := windows.UTF16PtrFromString(current)
	if windows.GetDriveType(drive) != windows.DRIVE_FIXED {
		return nil, nil, ErrUnsafe
	}
	var files []*os.File
	closeAll := func() {
		for i := len(files) - 1; i >= 0; i-- {
			files[i].Close()
		}
	}
	parts := strings.Split(canonical[3:], string(os.PathSeparator))
	for i, part := range parts {
		current = filepath.Join(current, part)
		directory := i < len(parts)-1
		share := uint32(windows.FILE_SHARE_READ)
		flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
		access := uint32(windows.FILE_GENERIC_READ)
		if directory {
			share |= windows.FILE_SHARE_WRITE
			flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
			access = windows.FILE_READ_ATTRIBUTES
		}
		name, err := windows.UTF16PtrFromString(current)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		f := os.NewFile(uintptr(h), current)
		files = append(files, f)
		// Installed executables can legitimately have multiple hard links. Denying
		// writes and deletion on this handle pins the shared NTFS object itself.
		var info windows.ByHandleFileInformation
		kind, e := windows.GetFileType(h)
		if e == nil {
			e = windows.GetFileInformationByHandle(h, &info)
		}
		if e != nil || kind != windows.FILE_TYPE_DISK || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
			closeAll()
			return nil, nil, ErrUnsafe
		}
	}
	return files[len(files)-1], closeAll, nil
}
