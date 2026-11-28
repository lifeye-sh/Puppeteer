//go:build !linux && !windows

package projecttaskoutput

import (
	"archive/zip"
	"context"
	"os"
)

type Baseline struct{}

func Prepare(*os.Root, []string) (*Baseline, error) { return nil, ErrUnsupported }

func (*Baseline) Collect(context.Context, *zip.Writer, *os.Root) ([]File, []string, []string, error) {
	return nil, nil, nil, ErrUnsupported
}
