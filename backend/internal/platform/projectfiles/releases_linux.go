//go:build linux

package projectfiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const stateName = "release-state.json"
const intentName = "release-intent.json"

// Lock the directory inode itself: there is no replaceable lock-file pathname.
// All participating release operations must use this lock. Stage only creates
// distinct immutable candidates and does not mutate release metadata.
func lockRelease(ctx context.Context, root *os.Root) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := privateRoot(root)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			dir.Close()
			return nil, err
		}
		err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) && !errors.Is(err, unix.EINTR) {
			dir.Close()
			return nil, err
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			dir.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
func readReleaseJSON(root *os.Root, name string, out any) error {
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 1 || st.Size() > releaseMetadataLimit || !matchesFile(st, Entry{Size: st.Size(), Mode: 0600}) {
		return ErrIntegrity
	}
	b, err := io.ReadAll(io.LimitReader(f, releaseMetadataLimit+1))
	if err != nil {
		return err
	}
	if len(b) > releaseMetadataLimit || json.Unmarshal(b, out) != nil {
		return ErrIntegrity
	}
	canonical, err := json.Marshal(out)
	// These are internal canonical files, not user-editable JSON. This also
	// rejects duplicates, aliases, unknown keys, omitted fields and trailing data.
	if err != nil || !bytes.Equal(b, canonical) {
		return ErrIntegrity
	}
	return nil
}
func loadRelease(root *os.Root, owner ReleaseOwner) (releaseState, ReleaseView, *releaseIntent, error) {
	var s releaseState
	var intent releaseIntent
	if !owner.valid() {
		return s, ReleaseView{}, nil, ErrInvalid
	}
	if err := readReleaseJSON(root, stateName, &s); err != nil {
		return s, ReleaseView{}, nil, err
	}
	v, err := s.view()
	if err != nil {
		return s, v, nil, err
	}
	if s.Owner != owner {
		return s, ReleaseView{}, nil, ErrReleaseOwner
	}
	err = readReleaseJSON(root, intentName, &intent)
	if errors.Is(err, fs.ErrNotExist) {
		return s, v, nil, nil
	}
	if err != nil {
		return s, v, nil, err
	}
	if _, _, err = intentPhase(s, intent); err != nil {
		return s, v, nil, err
	}
	v.PendingRequestID = intent.Request.RequestID
	return s, v, &intent, nil
}

// writeReleaseJSON persists a complete canonical file using a same-directory
// temporary inode. Once renamed, all subsequent failures are uncertain.
func writeReleaseJSON(root *os.Root, dir *os.File, name string, value any, exclusive bool, renamed func() error) (err error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > releaseMetadataLimit {
		return ErrInvalid
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	tmp := ".release-" + hex.EncodeToString(nonce[:]) + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, root.Remove(tmp))
		}
	}()
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	err = errors.Join(writeErr, f.Close())
	if err != nil {
		return err
	}
	if exclusive {
		err = unix.Renameat2(int(dir.Fd()), tmp, int(dir.Fd()), name, unix.RENAME_NOREPLACE)
	} else {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		return err
	}
	owned = false
	if renamed != nil {
		if err = renamed(); err != nil {
			return errors.Join(ErrUncertain, err)
		}
	}
	if err = dir.Sync(); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}
func syncRelease(root *os.Root, dir *os.File) error {
	f, err := root.OpenFile(stateName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	err = errors.Join(f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return dir.Sync()
}
func clearIntent(root *os.Root, dir *os.File) error {
	if err := root.Remove(intentName); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	if err := dir.Sync(); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}

func InitRelease(ctx context.Context, root *os.Root, owner ReleaseOwner) (ReleaseView, error) {
	if !owner.valid() {
		return ReleaseView{}, ErrInvalid
	}
	dir, err := lockRelease(ctx, root)
	if err != nil {
		return ReleaseView{}, err
	}
	defer dir.Close()
	if _, err = root.Lstat(stateName); errors.Is(err, fs.ErrNotExist) {
		if _, e := root.Lstat(intentName); !errors.Is(e, fs.ErrNotExist) {
			if e != nil {
				return ReleaseView{}, e
			}
			return ReleaseView{}, ErrIntegrity
		}
		if err = ctx.Err(); err != nil {
			return ReleaseView{}, err
		}
		s := releaseState{Version: 1, Owner: owner, Records: []releaseRecord{}}
		if err = writeReleaseJSON(root, dir, stateName, s, true, nil); err != nil {
			return ReleaseView{}, err
		}
	} else if err != nil {
		return ReleaseView{}, err
	}
	_, v, pending, err := loadRelease(root, owner)
	if err != nil {
		return v, err
	}
	if pending != nil {
		return v, ErrReleasePending
	}
	if err = syncRelease(root, dir); err != nil {
		return v, errors.Join(ErrUncertain, err)
	}
	return v, nil
}
func InspectRelease(ctx context.Context, root *os.Root, owner ReleaseOwner) (ReleaseView, error) {
	dir, err := lockRelease(ctx, root)
	if err != nil {
		return ReleaseView{}, err
	}
	defer dir.Close()
	_, v, _, err := loadRelease(root, owner)
	return v, err
}

func SwitchRelease(ctx context.Context, root *os.Root, req SwitchRequest) (SwitchResult, error) {
	return switchRelease(ctx, root, req, nil)
}

// checkpoint is internal test instrumentation; never supplied by a remote peer.
func switchRelease(ctx context.Context, root *os.Root, req SwitchRequest, checkpoint func(string) error) (SwitchResult, error) {
	var result SwitchResult
	req.Candidate = copyReceipt(req.Candidate)
	if !req.valid() {
		return result, ErrInvalid
	}
	dir, err := lockRelease(ctx, root)
	if err != nil {
		return result, err
	}
	defer dir.Close()
	s, view, pending, err := loadRelease(root, req.Owner)
	if err != nil {
		return result, err
	}
	if pending != nil {
		return result, ErrReleasePending
	}
	if old, found := s.result(req.RequestID); found {
		if old.RequestSHA256 != releaseDigest(req) {
			return result, ErrConflict
		}
		if err = syncRelease(root, dir); err != nil {
			return result, errors.Join(ErrUncertain, err)
		}
		old.Replayed = true
		return old, nil
	}
	if len(s.Records) >= MaxReleaseTransitions {
		return result, ErrReleaseCapacity
	}
	target, err := releaseTarget(view, req)
	if err != nil {
		return result, err
	}
	if _, err = Verify(ctx, root, *target); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	applied := s.append(req, "applied")
	aborted := s.append(req, "not_applied")
	intent := releaseIntent{Version: 1, Request: req, BeforeSHA256: releaseDigest(s), AppliedSHA256: releaseDigest(applied), AbortedSHA256: releaseDigest(aborted)}
	if err = writeReleaseJSON(root, dir, intentName, intent, true, nil); err != nil {
		return result, err
	}
	check := func(point string) error {
		if checkpoint != nil {
			if e := checkpoint(point); e != nil {
				return e
			}
		}
		return ctx.Err()
	}
	if err = check("intent_synced"); err != nil {
		return result, errors.Join(ErrUncertain, err)
	}
	if err = writeReleaseJSON(root, dir, stateName, applied, false, func() error { return check("state_renamed") }); err != nil {
		return result, errors.Join(ErrUncertain, err)
	}
	if err = check("state_synced"); err != nil {
		return result, errors.Join(ErrUncertain, err)
	}
	if err = clearIntent(root, dir); err != nil {
		return result, err
	}
	result, _ = applied.result(req.RequestID)
	return result, nil
}

// ReconcileRelease never reruns an unresolved activation. If the old state is
// still authoritative, it records not_applied; otherwise it confirms the exact
// recorded outcome and flushes it before clearing the intent.
func ReconcileRelease(ctx context.Context, root *os.Root, owner ReleaseOwner, requestID string) (SwitchResult, error) {
	var result SwitchResult
	if !validReleaseID(requestID) {
		return result, ErrInvalid
	}
	dir, err := lockRelease(ctx, root)
	if err != nil {
		return result, err
	}
	defer dir.Close()
	s, _, pending, err := loadRelease(root, owner)
	if err != nil {
		return result, err
	}
	if pending != nil {
		if pending.Request.RequestID != requestID {
			return result, ErrConflict
		}
		phase, before, e := intentPhase(s, *pending)
		if e != nil {
			return result, e
		}
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if phase == "before" {
			s = before.append(pending.Request, "not_applied")
			if err = writeReleaseJSON(root, dir, stateName, s, false, nil); err != nil {
				return result, errors.Join(ErrUncertain, err)
			}
		}
		if err = syncRelease(root, dir); err != nil {
			return result, errors.Join(ErrUncertain, err)
		}
		if err = clearIntent(root, dir); err != nil {
			return result, err
		}
	} else {
		if _, found := s.result(requestID); !found {
			return result, fs.ErrNotExist
		}
		if err = syncRelease(root, dir); err != nil {
			return result, errors.Join(ErrUncertain, err)
		}
	}
	result, _ = s.result(requestID)
	result.Reconciled = true
	return result, nil
}

// OpenCurrent pins the selected payload directory for a consumer. Existing
// handles keep the old version after a switch. It does not restart consumers.
func OpenCurrent(ctx context.Context, root *os.Root, owner ReleaseOwner) (*os.Root, ReleaseView, error) {
	dir, err := lockRelease(ctx, root)
	if err != nil {
		return nil, ReleaseView{}, err
	}
	defer dir.Close()
	_, v, pending, err := loadRelease(root, owner)
	if err != nil {
		return nil, v, err
	}
	if pending != nil {
		return nil, v, ErrReleasePending
	}
	if v.Current == nil {
		return nil, v, ErrNoActiveRelease
	}
	if _, err = Verify(ctx, root, *v.Current); err != nil {
		return nil, v, err
	}
	payload, err := root.OpenRoot(v.Current.Candidate() + "/payload")
	return payload, v, err
}
