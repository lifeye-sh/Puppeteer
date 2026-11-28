//go:build windows

package projectwindowsjob

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"puppeteer/backend/internal/platform/projectlogs"
	"puppeteer/backend/internal/platform/projectscm"
	"puppeteer/backend/internal/platform/projectwrapper"
)

var eventAPI = windows.NewLazySystemDLL("wevtapi.dll")
var evtQuery = eventAPI.NewProc("EvtQuery")
var evtNext = eventAPI.NewProc("EvtNext")
var evtRender = eventAPI.NewProc("EvtRender")
var evtClose = eventAPI.NewProc("EvtClose")

func nativeOutput(ctx context.Context, v Version, pid uint32) (projectwrapper.Output, error) {
	var out projectwrapper.Output
	proc, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return out, e
	}
	defer windows.CloseHandle(proc)
	var born, end, kernel, user windows.Filetime
	if e = windows.GetProcessTimes(proc, &born, &end, &kernel, &user); e != nil {
		return out, e
	}
	start := time.Unix(0, born.Nanoseconds()).UTC().Format(time.RFC3339Nano)
	// The source is derived from the locally bound SCM identity and the live PID.
	// Only this process invocation in the Application channel can match.
	filter := fmt.Sprintf("*[System[Provider[@Name='%s'] and Execution[@ProcessID=%d] and TimeCreated[@SystemTime >= '%s']]]", v.Spec.Identity.ServiceName(), pid, start)
	channel, _ := windows.UTF16PtrFromString("Application")
	query, _ := windows.UTF16PtrFromString(filter)
	h, _, err := evtQuery.Call(0, uintptr(unsafe.Pointer(channel)), uintptr(unsafe.Pointer(query)), 0x1|0x200)
	if h == 0 {
		return out, err
	}
	defer evtClose.Call(h)
	var lines []string
	for i := 0; i < 17; i++ {
		if e = ctx.Err(); e != nil {
			return out, e
		}
		var event uintptr
		var n uint32
		ok, _, err := evtNext.Call(h, 1, uintptr(unsafe.Pointer(&event)), 1000, 0, uintptr(unsafe.Pointer(&n)))
		if ok == 0 {
			if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
				break
			}
			return out, err
		}
		if n != 1 || event == 0 {
			return out, ErrInvalid
		}
		if i == 16 {
			evtClose.Call(event)
			out.Truncated = true
			break
		}
		line, err := eventLine(event)
		evtClose.Call(event)
		if err != nil {
			return out, err
		}
		if line == "" {
			out.Truncated = true
			continue
		}
		lines = append(lines, line)
	}
	var b strings.Builder
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
		b.WriteByte('\n')
	}
	text, cut := projectlogs.Redact(b.String(), v.Spec.Arguments)
	out.Text = text
	out.Truncated = out.Truncated || cut
	return out, nil
}
func eventLine(event uintptr) (string, error) {
	var size, properties uint32
	ok, _, e := evtRender.Call(0, event, 1, 0, 0, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&properties)))
	if ok != 0 || !errors.Is(e, windows.ERROR_INSUFFICIENT_BUFFER) || size < 2 {
		return "", ErrInvalid
	}
	if size > 64<<10 {
		return "", nil
	}
	data := make([]uint16, (size+1)/2)
	ok, _, e = evtRender.Call(0, event, 1, uintptr(size), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&properties)))
	if ok == 0 {
		return "", e
	}
	var row struct {
		ID        uint32 `xml:"System>EventID"`
		Level     uint32 `xml:"System>Level"`
		Timestamp struct {
			At string `xml:"SystemTime,attr"`
		} `xml:"System>TimeCreated"`
		Values []string `xml:"EventData>Data"`
	}
	if e := xml.Unmarshal([]byte(windows.UTF16ToString(data)), &row); e != nil {
		return "", e
	}
	return fmt.Sprintf("%s event=%d level=%d %s", row.Timestamp.At, row.ID, row.Level, strings.Join(row.Values, " ")), nil
}
func observeOutput(ctx context.Context, s Scope, q PreparedExecution, jobs storage, guard func(context.Context) error) (Record, error) {
	d := nativeRecovery{nativeDriver{s}}
	r, e := observeRuntime(ctx, s, q, jobs, d, guard)
	if e != nil {
		return Record{}, e
	}
	live := r.Runtime
	if live.Integrity != "verified" || live.State != "running" || r.Installed == nil {
		return Record{}, ErrConflict
	}
	proc, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, live.ProcessID)
	if e != nil {
		return Record{}, e
	}
	defer windows.CloseHandle(proc)
	v := *r.Installed
	var output projectwrapper.Output
	if s.NativeExecutable != "" {
		output, e = nativeOutput(ctx, v, live.ProcessID)
	} else {
		output, e = projectwrapper.ReadOutput(ctx, live.ProcessID, v.ConfigSHA256)
	}
	if e != nil {
		return Record{}, e
	}
	after, e := projectscm.Inspect(ctx, v.Spec)
	if e != nil {
		return Record{}, e
	}
	if after.State != "running" || after.ProcessID != live.ProcessID {
		return Record{}, ErrConflict
	}
	if e = guard(ctx); e != nil {
		return Record{}, e
	}
	r.Output = &ServiceOutput{Body: []byte(output.Text), Truncated: output.Truncated, ProcessID: live.ProcessID}
	r.Runtime = nil
	return r, nil
}
