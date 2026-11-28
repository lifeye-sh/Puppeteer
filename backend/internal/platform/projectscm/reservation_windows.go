//go:build windows

package projectscm

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/winprivate"
)

var serviceSIDPattern = regexp.MustCompile(`S-1-5-80-[0-9]+-[0-9]+-[0-9]+-[0-9]+-[0-9]+`)

type sidOutput struct{ bytes.Buffer }

func (w *sidOutput) Write(p []byte) (int, error) {
	if w.Len()+len(p) > 4096 {
		return 0, ErrInvalid
	}
	return w.Buffer.Write(p)
}

// ReservedSID obtains the name-derived service SID before installation. It is
// read-only and is not evidence that a service exists or has the correct token.
// ApplicationSID must still verify the installed definition before it starts.
func ReservedSID(ctx context.Context, id Identity) (string, error) {
	if !id.valid() {
		return "", ErrInvalid
	}
	if e := ctx.Err(); e != nil {
		return "", e
	}
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return "", e
	}
	root, e := windows.GetWindowsDirectory()
	if e != nil {
		return "", e
	}
	life, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(life, filepath.Join(system, "sc.exe"), "showsid", id.ServiceName())
	cmd.Env = []string{"SystemRoot=" + root}
	cmd.Dir = system
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = time.Second
	var output sidOutput
	cmd.Stdout = &output
	cmd.Stderr = &output
	if e = cmd.Run(); e != nil {
		return "", errors.Join(ErrUnsupported, life.Err())
	}
	if e = life.Err(); e != nil {
		return "", e
	}
	matches := serviceSIDPattern.FindAllString(output.String(), -1)
	if len(matches) != 1 || !winprivate.ValidApplicationSID(matches[0]) {
		return "", ErrConflict
	}
	return matches[0], nil
}
