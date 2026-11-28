//go:build linux

package projectssh

import (
	"bytes"
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"math"
	"os"
	"strings"
)

func collect(ctx context.Context, q Request) (Evidence, error) {
	e := Evidence{Directory: "unavailable", Architecture: "other"}
	var kernel unix.Utsname
	if err := unix.Uname(&kernel); err != nil {
		return e, err
	}
	switch string(bytes.TrimRight(kernel.Machine[:], "\x00")) {
	case "x86_64":
		e.Architecture = "amd64"
	case "aarch64":
		e.Architecture = "arm64"
	}
	if st, err := os.Stat("/run/systemd/system"); err == nil {
		e.Systemd = st.IsDir()
	}
	if st, err := os.Stat("/usr/bin/docker"); err == nil {
		e.DockerCLI = st.Mode().IsRegular() && st.Mode().Perm()&0111 != 0
	}
	// Anchor each component to the preceding directory descriptor. O_NOFOLLOW
	// rejects symlinks and magic links, including on kernels without openat2.
	fd, err := unix.Open("/", unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_PATH, 0)
	if err != nil {
		return e, err
	}
	for _, part := range strings.Split(q.Directory[1:], "/") {
		next, openErr := unix.Openat(fd, part, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_PATH|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		fd, err = next, openErr
		if err != nil {
			break
		}
	}
	if errors.Is(err, unix.ENOENT) {
		e.Directory = "missing"
		return e, nil
	}
	if err != nil {
		return e, nil
	}
	defer unix.Close(fd)
	var st unix.Statfs_t
	if err = unix.Fstatfs(fd, &st); err != nil || st.Bsize <= 0 || st.Bavail > uint64(math.MaxInt64)/uint64(st.Bsize) {
		return e, nil
	}
	e.Directory = "present"
	e.FreeBytes = int64(st.Bavail) * int64(st.Bsize)
	e.Writable = st.Flags&unix.ST_RDONLY == 0 && unix.Faccessat2(fd, "", unix.W_OK|unix.X_OK, unix.AT_EMPTY_PATH|unix.AT_EACCESS) == nil
	return e, ctx.Err()
}
