//go:build linux

package projectsystemd

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
)

func SupportsStateDirectory(ctx context.Context) error {
	raw, e := command(ctx, "show", "--property=Version", "--value")
	if e != nil {
		return e
	}
	version := strings.TrimSpace(string(raw))
	end := 0
	for end < len(version) && version[end] >= '0' && version[end] <= '9' {
		end++
	}
	if end == 0 {
		return ErrUnsupported
	}
	major, e := strconv.Atoi(version[:end])
	if e != nil || major < 244 {
		return ErrUnsupported
	}
	return nil
}

func CheckTarget(ctx context.Context, id Identity, previous *Receipt) error {
	if !id.valid() || previous != nil && previous.Identity != id {
		return ErrInvalid
	}
	l, e := acquire(ctx)
	if e != nil {
		return e
	}
	defer l.close()
	if previous != nil {
		state, e := l.inspect(ctx, *previous)
		if e != nil {
			return e
		}
		if !ready(state) || state.ActiveState != "active" && state.ActiveState != "inactive" && state.ActiveState != "failed" {
			return ErrBusy
		}
		return nil
	}
	if _, e = l.root.Lstat(id.ServiceName()); !errors.Is(e, os.ErrNotExist) {
		return ErrExternal
	}
	state, _, e := show(ctx, id.ServiceName())
	if e != nil {
		return e
	}
	if state.LoadState != "not-found" {
		return ErrExternal
	}
	return nil
}
