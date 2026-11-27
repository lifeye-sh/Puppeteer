//go:build windows

package projecttaskoutput

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"puppeteer/backend/internal/platform/winprivate"
)

type identity struct{ volume, indexHigh, indexLow uint32 }
type fileState struct {
	identity
	size  int64
	mtime windows.Filetime
}

func directory(root *os.Root) (*os.File, identity, error) {
	if root == nil {
		return nil, identity{}, errors.New("missing task working directory")
	}
	dir, err := root.Open(".")
	if err != nil {
		return nil, identity{}, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(windows.Handle(dir.Fd()), &info); err != nil {
		dir.Close()
		return nil, identity{}, err
	}
	return dir, identity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}, nil
}
func pin(dir *os.File, name string) (*os.File, *fileState, error) {
	f, info, err := winprivate.OpenLocalResult(dir, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	return f, &fileState{identity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}, size, info.LastWriteTime}, nil
}
func readResult(ctx context.Context, dir *os.File, name string, remaining int64) (*fileState, []byte, error) {
	f, st, err := pin(dir, name)
	if err != nil || f == nil {
		return nil, nil, err
	}
	defer f.Close()
	if st.size < 0 || st.size > MaxFileBytes || st.size > remaining {
		return nil, nil, fmt.Errorf("result %q exceeds the archive byte limit", name)
	}
	data, err := io.ReadAll(io.LimitReader(&cancellableReader{ctx, f}, st.size+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) != st.size {
		return nil, nil, fmt.Errorf("result %q changed during collection", name)
	}
	if err = namedState(dir, name, *st); err != nil {
		return nil, nil, err
	}
	return st, data, nil
}
