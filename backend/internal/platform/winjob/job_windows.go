//go:build windows

package winjob

import (
	"context"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/winprivate"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

type Process struct {
	cancel context.CancelFunc
	done   chan struct{}
	result Result
	pid    uint32
}

func (p *Process) Wait() Result { <-p.done; return p.result }
func (p *Process) Stop() Result { p.cancel(); return p.Wait() }
func (p *Process) PID() uint32  { return p.pid }

func processInput(s Spec) ([]uint16, error) {
	if !filepath.IsAbs(s.Executable) || !filepath.IsAbs(s.Directory) || !strings.HasSuffix(strings.ToLower(s.Executable), ".exe") || len(s.Arguments) > 64 || len(s.Environment) > 128 || s.MaxProcesses < 1 || s.MaxProcesses > 128 {
		return nil, ErrInvalid
	}
	values := append([]string{s.Executable, s.Directory}, s.Arguments...)
	values = append(values, s.Environment...)
	total := 0
	for _, value := range values {
		total += len(value)
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) || len(value) > 8192 {
			return nil, ErrInvalid
		}
	}
	if total > 65536 {
		return nil, ErrInvalid
	}
	env := append([]string{}, s.Environment...)
	seen := map[string]bool{}
	for _, item := range env {
		key, _, ok := strings.Cut(item, "=")
		if !ok || key == "" || strings.ContainsAny(key, "\r\n") || seen[strings.ToUpper(key)] {
			return nil, ErrInvalid
		}
		seen[strings.ToUpper(key)] = true
	}
	sort.Slice(env, func(i, j int) bool { return strings.ToUpper(env[i]) < strings.ToUpper(env[j]) })
	block := utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
	if len(block) > 32767 {
		return nil, ErrInvalid
	}
	return block, nil
}

func Start(ctx context.Context, s Spec) (*Process, error) { return start(ctx, s, "", nil, nil) }

// StartApplication is the service-only entry point. It independently checks the
// effective low-privilege service identity immediately before creating its job.
func StartApplication(ctx context.Context, s Spec, readerSID string, output io.Writer) (*Process, error) {
	if !strings.HasPrefix(readerSID, "S-1-5-80-") {
		return nil, ErrPrivilege
	}
	return start(ctx, s, readerSID, output, nil)
}

// StartTask captures stdout and stderr separately under the current non-elevated account.
func StartTask(ctx context.Context, s Spec, stdout, stderr io.Writer) (*Process, error) {
	if stdout == nil || stderr == nil {
		return nil, ErrInvalid
	}
	return start(ctx, s, "", stdout, stderr)
}
func start(ctx context.Context, s Spec, readerSID string, output, stderr io.Writer) (*Process, error) {
	environment, e := processInput(s)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if readerSID != "" {
		if e = winprivate.RequireApplicationIdentity(readerSID); e != nil {
			return nil, e
		}
	} else {
		token := windows.GetCurrentProcessToken()
		user, e := token.GetTokenUser()
		if e != nil {
			return nil, e
		}
		if user.User.Sid.String() == "S-1-5-18" || token.IsElevated() {
			return nil, ErrPrivilege
		}
	}
	for _, name := range []string{s.Executable, s.Directory} {
		info, e := os.Lstat(name)
		if e != nil {
			return nil, e
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrInvalid
		}
	}
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return nil, e
	}
	owned := true
	defer func() {
		if owned {
			windows.CloseHandle(job)
		}
	}()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	limits.BasicLimitInformation.ActiveProcessLimit = s.MaxProcesses
	if _, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		return nil, e
	}
	count := uint32(1)
	if output != nil {
		count++
	}
	attributes, e := windows.NewProcThreadAttributeList(count)
	if e != nil {
		return nil, e
	}
	defer attributes.Delete()
	jobs := []windows.Handle{job}
	// PROC_THREAD_ATTRIBUTE_JOB_LIST associates the child during CreateProcess,
	// before user code can run. Never fall back to post-creation assignment.
	if e = attributes.Update(0x0002000D, unsafe.Pointer(&jobs[0]), unsafe.Sizeof(job)); e != nil {
		return nil, e
	}
	start := windows.StartupInfoEx{ProcThreadAttributeList: attributes.List()}
	start.Cb = uint32(unsafe.Sizeof(start))
	var readers []*os.File
	var outputs []io.Writer
	var inherited []windows.Handle
	defer func() {
		for _, r := range readers {
			r.Close()
		}
	}()
	if output != nil {
		in, err := os.Open(os.DevNull)
		if err != nil {
			return nil, err
		}
		defer in.Close()
		handles := []*os.File{in}
		outputs = []io.Writer{output}
		if stderr != nil {
			outputs = append(outputs, stderr)
		}
		for range outputs {
			reader, writer, err := os.Pipe()
			if err != nil {
				return nil, err
			}
			readers = append(readers, reader)
			handles = append(handles, writer)
			defer writer.Close()
		}
		inherited = make([]windows.Handle, len(handles))
		for i, handle := range handles {
			if err = windows.DuplicateHandle(windows.CurrentProcess(), windows.Handle(handle.Fd()), windows.CurrentProcess(), &inherited[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
				return nil, err
			}
			defer windows.CloseHandle(inherited[i])
		}
		if err = attributes.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&inherited[0]), uintptr(len(inherited))*unsafe.Sizeof(inherited[0])); err != nil {
			return nil, err
		}
		start.Flags |= windows.STARTF_USESTDHANDLES
		start.StdInput = inherited[0]
		start.StdOutput = inherited[1]
		start.StdErr = inherited[len(inherited)-1]
	}
	executable, e := windows.UTF16PtrFromString(s.Executable)
	if e != nil {
		return nil, e
	}
	command, e := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{s.Executable}, s.Arguments...)))
	if e != nil {
		return nil, e
	}
	directory, e := windows.UTF16PtrFromString(s.Directory)
	if e != nil {
		return nil, e
	}
	var process windows.ProcessInformation
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	e = windows.CreateProcess(executable, command, nil, nil, output != nil, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, &environment[0], directory, &start.StartupInfo, &process)
	runtime.KeepAlive(jobs)
	runtime.KeepAlive(environment)
	if e != nil {
		return nil, e
	}
	runtime.KeepAlive(inherited)
	drains := make(chan error, len(readers))
	for i, reader := range readers {
		go func() { defer reader.Close(); _, err := io.Copy(outputs[i], reader); drains <- err }()
	}
	outputReaders := readers
	readers = nil // goroutines now own the handles
	windows.CloseHandle(process.Thread)
	life, cancel := context.WithCancel(ctx)
	p := &Process{cancel: cancel, done: make(chan struct{}), pid: process.ProcessId}
	owned = false
	go func() {
		defer close(p.done)
		defer func() {
			timer := time.NewTimer(3 * time.Second)
			defer timer.Stop()
			for range outputReaders {
				select {
				case err := <-drains:
					p.result.Err = errors.Join(p.result.Err, err)
				case <-timer.C:
					for _, r := range outputReaders {
						r.Close()
					}
					p.result.Err = errors.Join(p.result.Err, ErrCleanup)
					<-drains
				}
			}
		}()
		defer cancel()
		defer windows.CloseHandle(job)
		defer windows.CloseHandle(process.Process)
		for {
			status, e := windows.WaitForSingleObject(process.Process, 25)
			if e != nil {
				p.result.Err = e
				break
			}
			if status == windows.WAIT_OBJECT_0 {
				break
			}
			if life.Err() != nil {
				p.result.Cancelled = true
				break
			}
		}
		// A successful parent exit must not leave detached descendants running.
		if e := windows.TerminateJobObject(job, 1); e != nil {
			p.result.Err = errors.Join(p.result.Err, ErrCleanup, e)
			return
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			var accounting struct {
				UserTime, KernelTime, PeriodUserTime, PeriodKernelTime           int64
				PageFaults, TotalProcesses, ActiveProcesses, TerminatedProcesses uint32
			}
			e := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil)
			if e != nil {
				p.result.Err = errors.Join(p.result.Err, ErrCleanup, e)
				return
			}
			if accounting.ActiveProcesses == 0 {
				break
			}
			if time.Now().After(deadline) {
				p.result.Err = errors.Join(p.result.Err, ErrCleanup)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if e := windows.GetExitCodeProcess(process.Process, &p.result.ExitCode); e != nil {
			p.result.Err = errors.Join(p.result.Err, e)
		}
	}()
	return p, nil
}
