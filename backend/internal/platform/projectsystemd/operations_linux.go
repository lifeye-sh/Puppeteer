//go:build linux

package projectsystemd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const journalName = "operations.json"

// The caller supplies one stable private root per deployment unit. Directory
// locks only coordinate callers using that same inode, not arbitrary root users.
func lockOperations(ctx context.Context, root *os.Root) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if os.Geteuid() != 0 {
		return nil, ErrDenied
	}
	if root == nil {
		return nil, ErrInvalid
	}
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	if err = operationMetadata(f, true); err != nil {
		f.Close()
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			f.Close()
			return nil, err
		}
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			f.Close()
			return nil, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func operationMetadata(f *os.File, directory bool) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Uid != 0 || s.Gid != 0 {
		return ErrJournal
	}
	if directory {
		if st.Mode() != os.ModeDir|0700 {
			return ErrJournal
		}
	} else if st.Mode() != 0600 || !st.Mode().IsRegular() || s.Nlink != 1 || st.Size() < 1 || st.Size() > maxJournalBytes {
		return ErrJournal
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err := unix.Fgetxattr(int(f.Fd()), name, nil)
		if !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) {
			return errors.Join(ErrJournal, err)
		}
	}
	return nil
}

func readOperations(root *os.Root, identity Identity) (operationJournal, error) {
	var j operationJournal
	f, err := root.OpenFile(journalName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return j, err
	}
	defer f.Close()
	if err = operationMetadata(f, false); err != nil {
		return j, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxJournalBytes+1))
	if err != nil {
		return j, err
	}
	if len(raw) > maxJournalBytes {
		return j, ErrJournal
	}
	if err = json.Unmarshal(raw, &j); err != nil {
		return j, ErrJournal
	}
	canonical, err := json.Marshal(j)
	if err != nil || !bytes.Equal(raw, canonical) {
		return j, ErrJournal
	}
	return j, j.validate(identity)
}

// Sync on load confirms a previously renamed record before it can authorize a
// replay response or a successor. This is not a power-loss certification.
func syncOperations(root *os.Root, dir *os.File) error {
	f, err := root.OpenFile(journalName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	err = errors.Join(operationMetadata(f, false), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return dir.Sync()
}

func saveOperations(root *os.Root, dir *os.File, j operationJournal, exclusive bool) (err error) {
	if err = j.validate(j.Identity); err != nil {
		return err
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	if len(raw) > maxJournalBytes {
		return ErrJournalFull
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return err
	}
	name := ".operation-" + hex.EncodeToString(random[:]) + ".tmp"
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, root.Remove(name))
		}
	}()
	if err = f.Chmod(0600); err == nil {
		err = f.Chown(0, 0)
	}
	if err == nil {
		_, err = f.Write(raw)
	}
	if err == nil {
		err = operationMetadata(f, false)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if exclusive {
		err = unix.Renameat2(int(dir.Fd()), name, int(dir.Fd()), journalName, unix.RENAME_NOREPLACE)
	} else {
		err = root.Rename(name, journalName)
	}
	if err != nil {
		return err
	}
	owned = false
	if err = dir.Sync(); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}

// InitOperations binds an empty root to one service identity. Existing journals
// are verified; nonempty directories without a journal are never adopted.
func InitOperations(ctx context.Context, root *os.Root, identity Identity) (OperationView, error) {
	if !identity.valid() {
		return OperationView{}, ErrInvalid
	}
	dir, err := lockOperations(ctx, root)
	if err != nil {
		return OperationView{}, err
	}
	defer dir.Close()
	j, err := readOperations(root, identity)
	if err == nil {
		if err = syncOperations(root, dir); err != nil {
			return OperationView{}, errors.Join(ErrUncertain, err)
		}
		return operationView(j), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return OperationView{}, err
	}
	names, err := dir.Readdirnames(1)
	if len(names) != 0 {
		return OperationView{}, ErrConflict
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return OperationView{}, err
	}
	j = operationJournal{Version: 1, OperationView: OperationView{Identity: identity, Records: []OperationRecord{}}}
	if err = saveOperations(root, dir, j, true); err != nil {
		return OperationView{}, err
	}
	return j.OperationView, nil
}

func operationView(j operationJournal) OperationView {
	for i := range j.Records {
		if j.Records[i].State == "running" {
			j.Records[i] = unresolved(j.Records[i])
		}
	}
	return j.OperationView
}

// InspectOperations waits for the local executor lock. A running intent found
// after acquiring it is unresolved. This does not inspect or change the service.
func InspectOperations(ctx context.Context, root *os.Root, identity Identity) (OperationView, error) {
	if !identity.valid() {
		return OperationView{}, ErrInvalid
	}
	dir, err := lockOperations(ctx, root)
	if err != nil {
		return OperationView{}, err
	}
	defer dir.Close()
	j, err := readOperations(root, identity)
	if err != nil {
		return OperationView{}, err
	}
	return operationView(j), nil
}

type operationExecutor func(context.Context, OperationRequest, Receipt) (Snapshot, error)

func performOperation(ctx context.Context, r OperationRequest, desired Receipt) (Snapshot, error) {
	var err error
	switch r.Operation {
	case "install":
		_, err = Install(ctx, *r.Spec)
	case "replace":
		_, err = Replace(ctx, *r.Previous, *r.Spec)
	case "start":
		return Start(ctx, desired)
	case "stop":
		return Stop(ctx, desired)
	case "reload":
		return Reload(ctx, desired)
	default:
		return Snapshot{}, ErrInvalid
	}
	if err != nil {
		return Snapshot{}, err
	}
	return Inspect(ctx, desired)
}

// ExecuteRecorded durably admits an operation before invoking systemd. Every
// post-admission error conservatively retains an unresolved reservation. No API
// clears that reservation: inspection/manual recovery policy is a later layer.
func ExecuteRecorded(ctx context.Context, root *os.Root, identity Identity, request OperationRequest) (OperationRecord, error) {
	return executeRecorded(ctx, root, identity, request, performOperation, nil)
}

func executeRecorded(ctx context.Context, root *os.Root, identity Identity, request OperationRequest, perform operationExecutor, checkpoint func(string) error) (OperationRecord, error) {
	// Copy pointer/slice input so stored intent and execution use one snapshot.
	raw, err := json.Marshal(request)
	if err != nil {
		return OperationRecord{}, ErrInvalid
	}
	var req OperationRequest
	if err = json.Unmarshal(raw, &req); err != nil {
		return OperationRecord{}, ErrInvalid
	}
	desired, err := req.desired(identity)
	if err != nil {
		return OperationRecord{}, err
	}
	dir, err := lockOperations(ctx, root)
	if err != nil {
		return OperationRecord{}, err
	}
	defer dir.Close()
	j, err := readOperations(root, identity)
	if err != nil {
		return OperationRecord{}, err
	}
	if err = syncOperations(root, dir); err != nil {
		return OperationRecord{}, errors.Join(ErrUncertain, err)
	}
	for _, record := range j.Records {
		if record.Request.RequestID == req.RequestID {
			if !sameRequest(record.Request, req) {
				return OperationRecord{}, ErrConflict
			}
			if record.State != "succeeded" {
				return unresolved(record), ErrUncertain
			}
			return record, nil
		}
	}
	if len(j.Records) > 0 && j.Records[len(j.Records)-1].State != "succeeded" {
		return OperationRecord{}, ErrUncertain
	}
	if req.ExpectedRevision != j.Revision {
		return OperationRecord{}, ErrConflict
	}
	if len(j.Records) == maxOperations {
		return OperationRecord{}, ErrJournalFull
	}
	if err = ctx.Err(); err != nil {
		return OperationRecord{}, err
	}
	record := OperationRecord{Request: req, Receipt: desired, State: "running"}
	j.Records = append(j.Records, record)
	j.Revision++
	// Reserve completion space before any side effect. The adapter bounds output.
	encoded, _ := json.Marshal(j)
	if len(encoded) > maxJournalBytes-(512<<10) {
		return OperationRecord{}, ErrJournalFull
	}
	if err = saveOperations(root, dir, j, false); err != nil {
		return unresolved(record), errors.Join(ErrUncertain, err)
	}
	if checkpoint != nil {
		if err = checkpoint("intent"); err != nil {
			return unresolved(record), errors.Join(ErrUncertain, err)
		}
	}
	snapshot, runErr := perform(ctx, req, desired)
	if checkpoint != nil {
		if err = checkpoint("effect"); err != nil {
			return unresolved(record), errors.Join(ErrUncertain, err)
		}
	}
	if runErr != nil || snapshot.Name != identity.ServiceName() {
		record = unresolved(record)
		if runErr == nil {
			runErr = ErrJournal
		}
	} else {
		record.State = "succeeded"
		record.Snapshot = &snapshot
	}
	j.Records[len(j.Records)-1] = record
	if err = saveOperations(root, dir, j, false); err != nil {
		return unresolved(record), errors.Join(ErrUncertain, runErr, err)
	}
	if runErr != nil {
		return record, errors.Join(ErrUncertain, runErr)
	}
	return record, nil
}
