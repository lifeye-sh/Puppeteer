//go:build windows

package projectwrapper

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"puppeteer/backend/internal/platform/winprivate"
	"strconv"
	"time"
	"unsafe"
)

const maxOutputFrame = 28 << 10

func outputPipe(pid uint32, hash string) (*uint16, error) {
	if pid == 0 || !hashPattern.MatchString(hash) {
		return nil, ErrInvalid
	}
	return windows.UTF16PtrFromString(`\\.\pipe\nt-pdr-output-` + strconv.FormatUint(uint64(pid), 10) + "-" + hash)
}
func tick(ctx context.Context) bool {
	timer := time.NewTimer(60 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Only the verified LocalSystem Agent and the unit's service SID can connect.
// No path, PID or command supplied by the browser reaches this listener.
func serveOutput(ctx context.Context, reader, hash string, b *outputBuffer) error {
	name, e := outputPipe(uint32(os.Getpid()), hash)
	if e != nil {
		return e
	}
	if e = winprivate.RequireApplicationIdentity(reader); e != nil {
		return e
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;" + reader + ")")
	if e != nil {
		return e
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, e := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE, windows.PIPE_TYPE_BYTE|windows.PIPE_NOWAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, maxOutputFrame, 16, 1000, &sa)
	if e != nil {
		return e
	}
	go func() {
		defer windows.CloseHandle(h)
		for ctx.Err() == nil {
			e := windows.ConnectNamedPipe(h, nil)
			if errors.Is(e, windows.ERROR_PIPE_LISTENING) {
				if !tick(ctx) {
					return
				}
				continue
			}
			if e != nil && !errors.Is(e, windows.ERROR_PIPE_CONNECTED) {
				if errors.Is(e, windows.ERROR_NO_DATA) {
					_ = windows.DisconnectNamedPipe(h)
					continue
				}
				return
			}
			// In NOWAIT mode a successful initial call only arms the listener.
			if e == nil {
				if !tick(ctx) {
					return
				}
				continue
			}
			body, _ := json.Marshal(b.snapshot())
			frame := make([]byte, 4, len(body)+4)
			binary.LittleEndian.PutUint32(frame, uint32(len(body)))
			frame = append(frame, body...)
			var written uint32
			if windows.WriteFile(h, frame, &written, nil) == nil && int(written) == len(frame) {
				until := time.Now().Add(2 * time.Second)
				for time.Now().Before(until) {
					var ack [1]byte
					var n uint32
					err := windows.ReadFile(h, ack[:], &n, nil)
					if err == nil && n > 0 || err != nil && !errors.Is(err, windows.ERROR_NO_DATA) {
						break
					}
					if !tick(ctx) {
						return
					}
				}
			}
			_ = windows.DisconnectNamedPipe(h)
		}
	}()
	return nil
}
func ReadOutput(ctx context.Context, pid uint32, hash string) (Output, error) {
	var out Output
	if e := winprivate.RequireLocalSystem(); e != nil {
		return out, e
	}
	name, e := outputPipe(pid, hash)
	if e != nil {
		return out, e
	}
	life, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// An impersonation-level token must never be exposed to a lower-privilege pipe server.
	h, e := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
	if e != nil {
		return out, e
	}
	defer windows.CloseHandle(h)
	var server uint32
	if e = windows.GetNamedPipeServerProcessId(h, &server); e != nil || server != pid {
		return out, ErrIntegrity
	}
	mode := uint32(windows.PIPE_NOWAIT)
	if e = windows.SetNamedPipeHandleState(h, &mode, nil, nil); e != nil {
		return out, e
	}
	frame := make([]byte, maxOutputFrame)
	n := 0
	for life.Err() == nil {
		var received uint32
		e = windows.ReadFile(h, frame[n:], &received, nil)
		if e != nil && !errors.Is(e, windows.ERROR_NO_DATA) {
			return out, e
		}
		n += int(received)
		if n >= 4 {
			size := int(binary.LittleEndian.Uint32(frame[:4]))
			if size < 2 || size > len(frame)-4 || n > size+4 {
				return out, ErrIntegrity
			}
			if n == size+4 {
				dec := json.NewDecoder(bytes.NewReader(frame[4:n]))
				dec.DisallowUnknownFields()
				if e = dec.Decode(&out); e != nil || !out.Valid() {
					return Output{}, ErrIntegrity
				}
				var ack uint32
				_ = windows.WriteFile(h, []byte{1}, &ack, nil)
				return out, nil
			}
		}
		if !tick(life) {
			break
		}
	}
	return out, life.Err()
}
