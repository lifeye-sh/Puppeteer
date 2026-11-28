//go:build linux

package projectfilejob

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"puppeteer/backend/internal/platform/artifactzip"
	"puppeteer/backend/internal/platform/projectcompose"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
	"runtime"
	"syscall"
	"time"
)

const metadataName = "execution.json"

func currentTarget(r *projectfiles.Receipt) string {
	if r == nil {
		return ""
	}
	return "files/" + r.Candidate() + "/payload"
}
func checkCurrent(root *os.Root, previous *projectfiles.Receipt) error {
	target, err := root.Readlink("current")
	if previous == nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return ErrConflict
	}
	if err != nil || target != currentTarget(previous) {
		return ErrConflict
	}
	return nil
}
func selectCurrent(root *os.Root, dir *os.File, previous *projectfiles.Receipt, next projectfiles.Receipt) (err error) {
	if err = checkCurrent(root, previous); err != nil {
		return err
	}
	name := ".current-" + next.AttemptID
	if err = root.Symlink(currentTarget(&next), name); err != nil {
		return err
	}
	owned := true
	defer func() {
		if owned {
			err = errors.Join(err, root.Remove(name))
		}
	}()
	if err = root.Rename(name, "current"); err != nil {
		return err
	}
	owned = false
	return dir.Sync()
}

func metadata(f *os.File, dir bool) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid != uint32(os.Geteuid()) {
		return ErrInvalid
	}
	if dir {
		if st.Mode() != os.ModeDir|0700 {
			return ErrInvalid
		}
	} else {
		if st.Mode() != 0600 || sys.Nlink != 1 || st.Size() < 1 || st.Size() > maxBytes {
			return ErrInvalid
		}
	}
	for _, name := range []string{"system.posix_acl_access", "system.posix_acl_default"} {
		_, err = unix.Fgetxattr(int(f.Fd()), name, nil)
		if !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.ENOTSUP) {
			return ErrInvalid
		}
	}
	return nil
}
func lock(ctx context.Context, root *os.Root) (*os.File, error) {
	if root == nil {
		return nil, ErrInvalid
	}
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	if err = metadata(f, true); err != nil {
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
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
func read(root *os.Root, o Owner) (journal, error) {
	var j journal
	f, err := root.OpenFile(metadataName, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return j, err
	}
	defer f.Close()
	if err = metadata(f, false); err != nil {
		return j, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return j, err
	}
	if len(raw) > maxBytes || json.Unmarshal(raw, &j) != nil {
		return j, ErrInvalid
	}
	canonical, err := json.Marshal(j)
	if err != nil || !bytes.Equal(canonical, raw) {
		return j, ErrInvalid
	}
	if err = j.validate(o); err != nil {
		return j, err
	}
	// Do not authorize replay/successors from an unconfirmed rename.
	if err = f.Sync(); err != nil {
		return j, errors.Join(ErrUnknown, err)
	}
	return j, nil
}
func save(root *os.Root, dir *os.File, j journal, initial bool) (err error) {
	if err = j.validate(j.Owner); err != nil {
		return err
	}
	raw, err := json.Marshal(j)
	if err != nil || len(raw) > maxBytes {
		return ErrInvalid
	}
	var token [16]byte
	if _, err = rand.Read(token[:]); err != nil {
		return err
	}
	name := ".execution-" + hex.EncodeToString(token[:]) + ".tmp"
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
		_, err = f.Write(raw)
	}
	if err == nil {
		err = metadata(f, false)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if initial {
		err = unix.Renameat2(int(dir.Fd()), name, int(dir.Fd()), metadataName, unix.RENAME_NOREPLACE)
	} else {
		err = root.Rename(name, metadataName)
	}
	if err != nil {
		return err
	}
	owned = false
	if err = dir.Sync(); err != nil {
		return errors.Join(ErrUnknown, err)
	}
	return nil
}

// Init only adopts an empty private root. An interrupted initialization must be
// inspected explicitly; it cannot silently bind an existing directory.
func Init(ctx context.Context, root *os.Root, o Owner) (View, error) {
	if !o.valid() {
		return View{}, ErrInvalid
	}
	dir, err := lock(ctx, root)
	if err != nil {
		return View{}, err
	}
	defer dir.Close()
	j, err := read(root, o)
	if err == nil {
		if err = dir.Sync(); err != nil {
			return View{}, errors.Join(ErrUnknown, err)
		}
		return visible(j), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return View{}, err
	}
	names, err := dir.Readdirnames(1)
	if len(names) != 0 {
		return View{}, ErrConflict
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return View{}, err
	}
	if err = root.Mkdir("files", 0700); err != nil {
		return View{}, err
	}
	files, err := root.OpenRoot("files")
	if err != nil {
		return View{}, err
	}
	defer files.Close()
	if _, err = projectfiles.InitRelease(ctx, files, o.releaseOwner()); err != nil {
		return View{}, err
	}
	j = journal{Version: 1, View: View{Owner: o, Records: []Record{}}}
	if err = save(root, dir, j, true); err != nil {
		return View{}, err
	}
	return j.View, nil
}
func visible(j journal) View {
	for i := range j.Records {
		if j.Records[i].State == projectrunner.Running {
			j.Records[i].State = projectrunner.Unknown
		}
	}
	return j.View
}
func Inspect(ctx context.Context, root *os.Root, o Owner) (View, error) {
	dir, err := lock(ctx, root)
	if err != nil {
		return View{}, err
	}
	defer dir.Close()
	j, err := read(root, o)
	if err != nil {
		return View{}, err
	}
	if err = dir.Sync(); err != nil {
		return View{}, errors.Join(ErrUnknown, err)
	}
	return visible(j), nil
}

// Execute never retries a recorded side effect. The grant is a trusted local
// authorization assertion; transport authentication must happen before this call.
func Execute(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, g projectrunner.FileGrant, data []byte) (Record, error) {
	return execute(ctx, root, o, q, g, data, nil)
}
func execute(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, g projectrunner.FileGrant, data []byte, checkpoint func(string) error) (Record, error) {
	return executeRelease(ctx, root, o, q, g, data, nil, checkpoint)
}

func ExecuteRelease(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, g projectrunner.FileGrant, data []byte, client *projectcompose.Client) (Record, error) {
	var runner composeRunner
	if client != nil {
		runner = client
	}
	return executeRelease(ctx, root, o, q, g, data, runner, nil)
}
func executeRelease(ctx context.Context, root *os.Root, o Owner, q projectrunner.FileRequest, g projectrunner.FileGrant, data []byte, runner composeRunner, checkpoint func(string) error) (out Record, err error) {
	if (q.Compose != nil) != (runner != nil) {
		return out, ErrScope
	}
	if err = q.Authorize(time.Now().UTC(), g); err != nil {
		return out, err
	}
	if !o.matches(q) || q.Platform != (projectrunner.Platform{OS: "linux", Architecture: runtime.GOARCH}) {
		return out, ErrScope
	}
	if int64(len(data)) != q.ArtifactSize {
		return out, ErrInvalid
	}
	data = bytes.Clone(data)
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != q.ArtifactSHA256 {
		return out, ErrInvalid
	}
	life, cancel := context.WithDeadline(ctx, q.Deadline)
	defer cancel()
	var cfg projectcompose.Config
	id := projectcompose.Identity{ProjectID: o.ProjectID, UnitID: o.UnitID}
	if q.Compose != nil {
		cfg, err = projectcompose.ArchiveConfig(life, data, id, q.Platform.Architecture, q.Compose.DefinitionSHA256)
		if err == nil && !projectcompose.HealthPortAllowed(cfg, q.Compose.Health) {
			return out, ErrScope
		}
	} else {
		_, err = artifactzip.Walk(life, data, nil)
	}
	if err != nil {
		return out, err
	}
	dir, err := lock(life, root)
	if err != nil {
		return out, err
	}
	defer dir.Close()
	j, err := read(root, o)
	if err != nil {
		return out, err
	}
	if err = dir.Sync(); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	digest, _ := q.Digest()
	for _, r := range j.Records {
		if r.Request.Binding.RequestID == q.Binding.RequestID {
			if r.RequestSHA256 != digest {
				return out, ErrConflict
			}
			if !r.terminal() {
				r.State = projectrunner.Unknown
				return r, ErrUnknown
			}
			return r, nil
		}
	}
	if len(j.Records) > 0 && !j.Records[len(j.Records)-1].terminal() {
		return out, ErrUnknown
	}
	if n := len(j.Operations); n > 0 && j.Operations[n-1].Result == nil {
		return out, ErrUnknown
	}
	if len(j.Records) >= maxRecords || q.Binding.LeaseEpoch <= j.Epoch {
		return out, ErrConflict
	}
	if err = q.Authorize(time.Now().UTC(), g); err != nil {
		return out, err
	}
	files, err := root.OpenRoot("files")
	if err != nil {
		return out, err
	}
	defer files.Close()
	v, err := projectfiles.InspectRelease(life, files, o.releaseOwner())
	if err != nil {
		return out, err
	}
	if v.Revision != q.ExpectedRevision || v.PendingRequestID != "" {
		return out, ErrConflict
	}
	if err = checkCurrent(root, v.Current); err != nil {
		return out, err
	}
	var lastHealthy projectrunner.FileRequest
	var previous *projectcompose.Config
	if n := len(j.Records); n > 0 {
		prev := j.Records[n-1].Request
		if (prev.Compose != nil) != (q.Compose != nil) {
			return out, ErrScope
		}
		if q.Compose != nil {
			previous, lastHealthy, err = lastHealthyCompose(root, id, j.Records)
			if err != nil {
				return out, err
			}
		}
	}
	if runner != nil {
		if err = runner.Preflight(life, q.Platform.Architecture, cfg, q.Compose.Health); err != nil {
			return out, err
		}
	}
	out = Record{Request: q, RequestSHA256: digest, State: projectrunner.Running, Phase: "admitted", StartedAt: time.Now().UTC()}
	j.Epoch = q.Binding.LeaseEpoch
	j.Records = append(j.Records, out)
	if err = save(root, dir, j, false); err != nil {
		return out, errors.Join(ErrUnknown, err)
	}
	defer func() {
		if err != nil {
			now := time.Now().UTC()
			out.State = projectrunner.Unknown
			out.Retention = ""
			out.FinishedAt = &now
			j.Records[len(j.Records)-1] = out
			err = errors.Join(ErrUnknown, err, save(root, dir, j, false))
		}
	}()
	check := func(phase string) error {
		if checkpoint != nil {
			if e := checkpoint(phase); e != nil {
				return e
			}
		}
		if e := life.Err(); e != nil {
			return e
		}
		return q.Authorize(time.Now().UTC(), g)
	}
	if err = check("admitted"); err != nil {
		return out, err
	}
	candidate, err := projectfiles.Stage(life, files, projectfiles.Input{AttemptID: q.Binding.RequestID, ArtifactSHA256: q.ArtifactSHA256}, data)
	if err != nil {
		return out, err
	}
	out.Candidate = &candidate
	out.Phase = "staged"
	j.Records[len(j.Records)-1] = out
	if err = save(root, dir, j, false); err != nil {
		return out, err
	}
	if err = check("staged"); err != nil {
		return out, err
	}
	activation, err := projectfiles.SwitchRelease(life, files, projectfiles.SwitchRequest{RequestID: q.Binding.RequestID, Owner: o.releaseOwner(), ExpectedRevision: q.ExpectedRevision, Action: "activate", Candidate: &candidate})
	if err != nil {
		return out, err
	}
	out.Phase = "activated"
	out.Activation = &activation
	if err = check("selected"); err != nil {
		return out, err
	}
	if err = selectCurrent(root, dir, v.Current, candidate); err != nil {
		return out, err
	}
	if err = check("activated"); err != nil {
		return out, err
	}
	if _, err = projectfiles.Verify(life, files, candidate); err != nil {
		return out, err
	}
	if runner != nil {
		// Persist dispatch intent before Docker can observe the request. Reentry
		// requires explicit verification, even when the caller lost the receipt.
		j.Records[len(j.Records)-1] = out
		if err = save(root, dir, j, false); err != nil {
			return out, err
		}
		if err = check("compose_dispatch"); err != nil {
			return out, err
		}
		_, err = runner.Apply(life, id, q.Platform.Architecture, cfg, previous)
		if err == nil {
			err = runner.VerifyReady(life, id, q.Platform.Architecture, cfg, q.Compose.Health)
		}
		if errors.Is(err, projectcompose.ErrUnhealthy) {
			if err = check("compose_recovery"); err != nil {
				return out, err
			}
			out.Recovery = "health_failed_removed"
			if previous != nil {
				out.Recovery = "health_failed_rolled_back"
				out.CurrentArtifactSHA256 = lastHealthy.ArtifactSHA256
			}
			j.Records[len(j.Records)-1] = out
			if err = save(root, dir, j, false); err != nil {
				return out, err
			}
			if previous == nil {
				err = runner.Remove(life, id, q.Platform.Architecture, cfg)
				if err == nil {
					err = runner.VerifyAbsent(life, id, q.Platform.Architecture, cfg)
				}
			} else {
				_, err = runner.Apply(life, id, q.Platform.Architecture, *previous, &cfg)
				if err == nil {
					err = runner.VerifyReady(life, id, q.Platform.Architecture, *previous, lastHealthy.Compose.Health)
				}
			}
		}
		if err != nil {
			return out, err
		}
		if err = check("compose_verified"); err != nil {
			return out, err
		}
	}
	if q.RetainVersions > 0 && out.Recovery == "" {
		out.Retention = "complete"
		if e := pruneReleases(life, root, dir, files, &j, out, q.RetainVersions); e != nil {
			out.Retention = "deferred"
		}
		if err = check("retention"); err != nil {
			return out, err
		}
	}
	now := time.Now().UTC()
	out.State = projectrunner.Succeeded
	if out.Recovery != "" {
		out.State = projectrunner.Failed
	}
	out.FinishedAt = &now
	j.Records[len(j.Records)-1] = out
	if err = save(root, dir, j, false); err != nil {
		return out, err
	}
	return out, nil
}
