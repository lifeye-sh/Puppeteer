//go:build windows

package projectiis

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/winprivate"
)

type boundedOutput struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := len(p)
	left := (512 << 10) - b.Len()
	if len(p) > left {
		p = p[:left]
		b.overflow = true
	}
	b.Buffer.Write(p)
	return n, nil
}
func execute(ctx context.Context, action string, s Spec, old *Spec) (Result, error) {
	q, err := prepare(action, s, old)
	if err != nil {
		return Result{}, err
	}
	if err = ctx.Err(); err != nil {
		return Result{}, err
	}
	if winprivate.RequireLocalSystem() != nil {
		return Result{}, ErrDenied
	}
	unlock, err := lockManager(ctx)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return Result{}, err
	}
	windir, err := windows.GetWindowsDirectory()
	if err != nil {
		return Result{}, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return Result{}, err
	}
	units := utf16.Encode([]rune(fixedCommand()))
	script := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(script[i*2:], u)
	}
	call, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(call, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(script))
	cmd.Env = []string{"SystemRoot=" + windir, "WINDIR=" + windir, "PATH=" + system, "SystemDrive=" + filepath.VolumeName(windir), "ComSpec=" + filepath.Join(system, "cmd.exe"), "TEMP=" + filepath.Join(windir, "Temp"), "TMP=" + filepath.Join(windir, "Temp")}
	cmd.Dir = system
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var output boundedOutput
	cmd.Stdout = &output
	runErr := cmd.Run()
	if call.Err() != nil {
		return Result{}, errors.Join(ErrUncertain, call.Err())
	}
	if runErr != nil || output.overflow {
		return Result{}, errors.Join(ErrUncertain, runErr)
	}
	var reply struct {
		Result     *Result `json:"result"`
		Stage      string  `json:"stage"`
		NativeCode int     `json:"nativeCode"`
		Error      string  `json:"error"`
		Mutated    bool    `json:"mutated"`
	}
	decoder := json.NewDecoder(bytes.NewReader(output.Bytes()))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&reply) != nil || decoder.Decode(new(any)) != io.EOF {
		return Result{}, ErrUncertain
	}
	if reply.Error != "" {
		var cause error = ErrConflict
		if reply.Mutated {
			cause = ErrUncertain
		}
		switch reply.Stage {
		case "request", "bindings", "certificates", "directory", "tls-registration", "pool", "commit", "ownership":
			if reply.Stage == "tls-registration" && reply.NativeCode != 0 {
				return Result{}, fmt.Errorf("%w at %s (Windows %d)", cause, reply.Stage, reply.NativeCode)
			}
			if reply.Error != "unsupported" {
				return Result{}, fmt.Errorf("%w at %s", cause, reply.Stage)
			}
		}
		if reply.Mutated {
			return Result{}, cause
		}
		if reply.Error == "unsupported" {
			return Result{}, ErrUnsupported
		}
		return Result{}, ErrConflict
	}
	if reply.Result == nil || reply.Result.SHA256 != q.Desired.SHA256 || reply.Result.PhysicalPath != s.PhysicalPath {
		return Result{}, ErrUncertain
	}
	out := *reply.Result
	if out.AnonymousIdentity != "unavailable" && out.AnonymousIdentity != "disabled" && out.AnonymousIdentity != "configured-account" && out.AnonymousIdentity != "application-pool" {
		return Result{}, ErrUncertain
	}
	valid := func(state string) bool {
		return state == "Started" || state == "Stopped" || state == "Starting" || state == "Stopping" || state == "Unknown"
	}
	if !valid(out.SiteState) || !valid(out.PoolState) {
		return Result{}, ErrUncertain
	}
	if q.Action == "start" && (out.SiteState != "Started" || out.PoolState != "Started") || q.Action == "stop" && (out.SiteState != "Stopped" || out.PoolState != "Stopped") {
		return out, ErrUncertain
	}
	return out, nil
}

func lockManager(ctx context.Context) (func(), error) {
	runtime.LockOSThread()
	keep := false
	defer func() {
		if !keep {
			runtime.UnlockOSThread()
		}
	}()
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)")
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	name, _ := windows.UTF16PtrFromString(`Global\NextTerminal-PDR-IIS`)
	handle, err := windows.CreateMutex(&sa, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	closeHandle := true
	defer func() {
		if closeHandle {
			windows.CloseHandle(handle)
		}
	}()
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		state, e := windows.WaitForSingleObject(handle, 50)
		if e != nil {
			return nil, e
		}
		switch state {
		case windows.WAIT_OBJECT_0:
			keep = true
			closeHandle = false
			return func() { windows.ReleaseMutex(handle); windows.CloseHandle(handle); runtime.UnlockOSThread() }, nil
		case windows.WAIT_ABANDONED:
			windows.ReleaseMutex(handle)
			return nil, ErrUncertain
		case uint32(windows.WAIT_TIMEOUT):
			continue
		default:
			return nil, ErrUncertain
		}
	}
}
