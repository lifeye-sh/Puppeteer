//go:build linux

package projectservicejob

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"puppeteer/backend/internal/platform/projectenvironment"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
	"strconv"
	"strings"
	"time"
)

type logBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *logBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := (256 << 10) - b.Len()
	if n > remaining {
		p = p[:remaining]
		b.overflow = true
	}
	b.Buffer.Write(p)
	return n, nil
}
func parseJournal(raw []byte, unit, invocation string, uid uint32) (string, int, error) {
	var text strings.Builder
	count := 0
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		count++
		if count > 101 {
			return "", 0, ErrInvalid
		}
		var entry map[string]json.RawMessage
		if json.Unmarshal(line, &entry) != nil {
			return "", 0, ErrInvalid
		}
		field := func(key string) string { var v string; _ = json.Unmarshal(entry[key], &v); return v }
		// stdout may retain the credentials of systemd's root-side stream setup.
		// Both trusted unit and invocation IDs must still match exactly.
		if field("_SYSTEMD_UNIT") != unit || field("_SYSTEMD_INVOCATION_ID") != invocation || field("_UID") != "0" && field("_UID") != strconv.FormatUint(uint64(uid), 10) {
			return "", 0, ErrScope
		}
		stamp, e := strconv.ParseInt(field("__REALTIME_TIMESTAMP"), 10, 64)
		if e != nil || stamp <= 0 {
			return "", 0, ErrInvalid
		}
		message := field("MESSAGE")
		if message == "" && string(entry["MESSAGE"]) != "\"\"" {
			message = "[non-text entry withheld]"
		}
		text.WriteString(time.UnixMicro(stamp).UTC().Format(time.RFC3339Nano))
		text.WriteByte(' ')
		text.WriteString(message)
		text.WriteByte('\n')
	}
	return text.String(), count, nil
}

// Logs reads only the latest completed deployment's currently installed service
// invocation. It does not change the service, journal, or execution revision.
func Logs(ctx context.Context, root *os.Root, s Scope, q Request) (LogsReceipt, error) {
	var out LogsReceipt
	digest, e := q.Digest(s)
	if e != nil {
		return out, e
	}
	dir, e := lock(ctx, root)
	if e != nil {
		return out, e
	}
	defer dir.Close()
	journal, e := read(root, s)
	if e != nil {
		return out, e
	}
	if len(journal.Records) == 0 {
		return out, ErrUnknown
	}
	r := journal.Records[len(journal.Records)-1]
	if r.RequestSHA256 != digest || r.State != projectrunner.Succeeded && r.State != projectrunner.Failed || r.Installed == nil {
		return out, ErrUnknown
	}
	v := *r.Installed
	if !v.Spec.CaptureLogs {
		return out, ErrUnsupported
	}
	if e = (nativeDriver{}).Verify(ctx, s, v); e != nil {
		return out, e
	}
	before, e := projectsystemd.Inspect(ctx, v.Definition)
	if e != nil {
		return out, e
	}
	if !invocationPattern.MatchString(before.InvocationID) || before.Job != "" || before.NeedDaemonReload {
		return out, ErrConflict
	}
	// Decode the same verified private environment used by this installed version.
	environment, e := readEnvironment(ctx, v)
	if e != nil {
		return out, e
	}
	defer clear(environment)
	variables, e := projectenvironment.Decode(environment)
	if e != nil {
		return out, e
	}
	values := make([]string, 0, len(variables))
	for _, v := range variables {
		values = append(values, v.Value)
	}
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(call, "/usr/bin/journalctl", "--no-pager", "--quiet", "--all", "--output=json", "--lines=101", "--output-fields=MESSAGE,_SYSTEMD_UNIT,_SYSTEMD_INVOCATION_ID,_UID", "_SYSTEMD_UNIT="+before.Name, "_SYSTEMD_INVOCATION_ID="+before.InvocationID, "_UID=0", "_UID="+strconv.FormatUint(uint64(s.UID), 10))
	cmd.Env = []string{"LANG=C", "LC_ALL=C", "SYSTEMD_PAGER=cat", "SYSTEMD_COLORS=0"}
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	var buffer logBuffer
	cmd.Stdout = &buffer
	if e = cmd.Run(); e != nil {
		clear(buffer.Bytes())
		return out, ErrUnknown
	}
	defer clear(buffer.Bytes())
	if buffer.overflow {
		return out, ErrInvalid
	}
	text, count, e := parseJournal(buffer.Bytes(), before.Name, before.InvocationID, s.UID)
	if e != nil {
		return out, e
	}
	out.Text, out.Truncated = redactLog(text, values)
	out.Truncated = out.Truncated || count >= 101
	after, e := projectsystemd.Inspect(ctx, v.Definition)
	if e != nil {
		return LogsReceipt{}, e
	}
	if after.InvocationID != before.InvocationID || after.MainPID != before.MainPID || after.ActiveState != before.ActiveState || after.Job != "" || after.NeedDaemonReload {
		return LogsReceipt{}, ErrConflict
	}
	if e = verifyEnvironment(ctx, v); e != nil {
		return LogsReceipt{}, e
	}
	out.Receipt, e = r.Receipt(s)
	if e != nil {
		return LogsReceipt{}, e
	}
	out.InvocationID = after.InvocationID
	out.ActiveState = after.ActiveState
	return out, ctx.Err()
}
