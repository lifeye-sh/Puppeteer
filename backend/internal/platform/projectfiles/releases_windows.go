//go:build windows

package projectfiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"puppeteer/backend/internal/platform/winprivate"
)

const stateName = "release-state.json"
const intentName = "release-intent.json"

type windowsReleaseLock struct {
	*winprivate.MachineTree
	guard *os.File
}

func (t *windowsReleaseLock) Close() error {
	return errors.Join(t.guard.Close(), t.MachineTree.Close())
}
func lockWindowsRelease(ctx context.Context, root *os.Root) (*windowsReleaseLock, error) {
	tree, e := winprivate.OpenMachineTree(root)
	if e != nil {
		return nil, e
	}
	guard, e := tree.Lock(ctx, "release.lock")
	if e != nil {
		tree.Close()
		return nil, e
	}
	return &windowsReleaseLock{tree, guard}, nil
}
func readWindowsReleaseJSON(tree *winprivate.MachineTree, name string, out any) error {
	raw, e := tree.ReadFile(name, releaseMetadataLimit)
	if e != nil {
		return e
	}
	if len(raw) == 0 || json.Unmarshal(raw, out) != nil {
		return ErrIntegrity
	}
	canonical, e := json.Marshal(out)
	if e != nil || !bytes.Equal(canonical, raw) {
		return ErrIntegrity
	}
	return nil
}
func loadWindowsRelease(tree *windowsReleaseLock, owner ReleaseOwner) (releaseState, ReleaseView, *releaseIntent, error) {
	var s releaseState
	var intent releaseIntent
	if !owner.valid() {
		return s, ReleaseView{}, nil, ErrInvalid
	}
	if e := readWindowsReleaseJSON(tree.MachineTree, stateName, &s); e != nil {
		return s, ReleaseView{}, nil, e
	}
	v, e := s.view()
	if e != nil {
		return s, v, nil, e
	}
	if s.Owner != owner {
		return s, ReleaseView{}, nil, ErrReleaseOwner
	}
	e = readWindowsReleaseJSON(tree.MachineTree, intentName, &intent)
	if errors.Is(e, fs.ErrNotExist) {
		return s, v, nil, nil
	}
	if e != nil {
		return s, v, nil, e
	}
	if _, _, e = intentPhase(s, intent); e != nil {
		return s, v, nil, e
	}
	v.PendingRequestID = intent.Request.RequestID
	return s, v, &intent, nil
}
func writeWindowsReleaseJSON(tree *windowsReleaseLock, name string, value any, exclusive bool, renamed func() error) error {
	raw, e := json.Marshal(value)
	if e != nil || len(raw) > releaseMetadataLimit {
		return ErrInvalid
	}
	if exclusive {
		e = tree.CreateAtomicFile(name, raw)
	} else {
		e = tree.ReplaceFile(name, raw)
	}
	if e != nil {
		if errors.Is(e, winprivate.ErrTreeUncertain) {
			return errors.Join(ErrUncertain, e)
		}
		return e
	}
	if renamed != nil {
		if e = renamed(); e != nil {
			return errors.Join(ErrUncertain, e)
		}
	}
	return nil
}
func syncWindowsRelease(tree *windowsReleaseLock) error {
	if e := tree.SyncFile(stateName); e != nil {
		return e
	}
	return tree.Sync()
}
func clearWindowsIntent(tree *windowsReleaseLock) error {
	if e := tree.RemoveFile(intentName); e != nil {
		return errors.Join(ErrUncertain, e)
	}
	return nil
}

func InitRelease(ctx context.Context, root *os.Root, owner ReleaseOwner) (ReleaseView, error) {
	dir, e := lockWindowsRelease(ctx, root)
	if e != nil {
		return ReleaseView{}, e
	}
	defer dir.Close()
	return initWindowsRelease(ctx, dir, owner)
}
func initWindowsRelease(ctx context.Context, dir *windowsReleaseLock, owner ReleaseOwner) (ReleaseView, error) {
	if !owner.valid() {
		return ReleaseView{}, ErrInvalid
	}
	var err error

	if _, err = dir.ReadFile(stateName, releaseMetadataLimit); errors.Is(err, fs.ErrNotExist) {
		if _, e := dir.ReadFile(intentName, releaseMetadataLimit); !errors.Is(e, fs.ErrNotExist) {
			if e != nil {
				return ReleaseView{}, e
			}
			return ReleaseView{}, ErrIntegrity
		}
		if err = ctx.Err(); err != nil {
			return ReleaseView{}, err
		}
		s := releaseState{Version: 1, Owner: owner, Records: []releaseRecord{}}
		if err = writeWindowsReleaseJSON(dir, stateName, s, true, nil); err != nil {
			return ReleaseView{}, err
		}
	} else if err != nil {
		return ReleaseView{}, err
	}
	_, v, pending, err := loadWindowsRelease(dir, owner)
	if err != nil {
		return v, err
	}
	if pending != nil {
		return v, ErrReleasePending
	}
	if err = syncWindowsRelease(dir); err != nil {
		return v, errors.Join(ErrUncertain, err)
	}
	return v, nil
}
func InspectRelease(ctx context.Context, root *os.Root, owner ReleaseOwner) (ReleaseView, error) {
	dir, err := lockWindowsRelease(ctx, root)
	if err != nil {
		return ReleaseView{}, err
	}
	defer dir.Close()
	_, v, _, err := loadWindowsRelease(dir, owner)
	return v, err
}

func SwitchRelease(ctx context.Context, root *os.Root, req SwitchRequest) (SwitchResult, error) {
	return switchWindowsRelease(ctx, root, req, nil)
}

// checkpoint is internal test instrumentation; never supplied by a remote peer.
func switchWindowsRelease(ctx context.Context, root *os.Root, req SwitchRequest, checkpoint func(string) error) (SwitchResult, error) {
	dir, e := lockWindowsRelease(ctx, root)
	if e != nil {
		return SwitchResult{}, e
	}
	defer dir.Close()
	return switchWindowsTree(ctx, dir, req, checkpoint)
}
func switchWindowsTree(ctx context.Context, dir *windowsReleaseLock, req SwitchRequest, checkpoint func(string) error) (SwitchResult, error) {
	var result SwitchResult
	req.Candidate = copyReceipt(req.Candidate)
	if !req.valid() {
		return result, ErrInvalid
	}

	s, view, pending, err := loadWindowsRelease(dir, req.Owner)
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
		if err = syncWindowsRelease(dir); err != nil {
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
	if _, err = verifyTree(ctx, windowsCandidateTree{dir.MachineTree}, *target); err != nil {
		return result, err
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	applied := s.append(req, "applied")
	aborted := s.append(req, "not_applied")
	intent := releaseIntent{Version: 1, Request: req, BeforeSHA256: releaseDigest(s), AppliedSHA256: releaseDigest(applied), AbortedSHA256: releaseDigest(aborted)}
	if err = writeWindowsReleaseJSON(dir, intentName, intent, true, nil); err != nil {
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
	if err = writeWindowsReleaseJSON(dir, stateName, applied, false, func() error { return check("state_renamed") }); err != nil {
		return result, errors.Join(ErrUncertain, err)
	}
	if err = check("state_synced"); err != nil {
		return result, errors.Join(ErrUncertain, err)
	}
	if err = clearWindowsIntent(dir); err != nil {
		return result, err
	}
	result, _ = applied.result(req.RequestID)
	return result, nil
}

// ReconcileRelease never reruns an unresolved activation. If the old state is
// still authoritative, it records not_applied; otherwise it confirms the exact
// recorded outcome and flushes it before clearing the intent.
func ReconcileRelease(ctx context.Context, root *os.Root, owner ReleaseOwner, requestID string) (SwitchResult, error) {
	dir, e := lockWindowsRelease(ctx, root)
	if e != nil {
		return SwitchResult{}, e
	}
	defer dir.Close()
	return reconcileWindowsTree(ctx, dir, owner, requestID)
}
func reconcileWindowsTree(ctx context.Context, dir *windowsReleaseLock, owner ReleaseOwner, requestID string) (SwitchResult, error) {
	var result SwitchResult
	if !validReleaseID(requestID) {
		return result, ErrInvalid
	}

	s, _, pending, err := loadWindowsRelease(dir, owner)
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
			if err = writeWindowsReleaseJSON(dir, stateName, s, false, nil); err != nil {
				return result, errors.Join(ErrUncertain, err)
			}
		}
		if err = syncWindowsRelease(dir); err != nil {
			return result, errors.Join(ErrUncertain, err)
		}
		if err = clearWindowsIntent(dir); err != nil {
			return result, err
		}
	} else {
		if _, found := s.result(requestID); !found {
			return result, fs.ErrNotExist
		}
		if err = syncWindowsRelease(dir); err != nil {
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
	dir, e := lockWindowsRelease(ctx, root)
	if e != nil {
		return nil, ReleaseView{}, e
	}
	defer dir.Close()
	return openWindowsCurrent(ctx, dir, owner)
}
func openWindowsCurrent(ctx context.Context, dir *windowsReleaseLock, owner ReleaseOwner) (*os.Root, ReleaseView, error) {

	_, v, pending, err := loadWindowsRelease(dir, owner)
	if err != nil {
		return nil, v, err
	}
	if pending != nil {
		return nil, v, ErrReleasePending
	}
	if v.Current == nil {
		return nil, v, ErrNoActiveRelease
	}
	if _, err = verifyTree(ctx, windowsCandidateTree{dir.MachineTree}, *v.Current); err != nil {
		return nil, v, err
	}
	candidate, err := dir.OpenDirectory(v.Current.Candidate())
	if err != nil {
		return nil, v, err
	}
	defer candidate.Close()
	payload, err := candidate.OpenDirectory("payload")
	if err != nil {
		return nil, v, err
	}
	defer payload.Close()
	pinned, err := payload.PinnedRoot()
	return pinned, v, err
}
