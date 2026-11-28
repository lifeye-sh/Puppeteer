//go:build windows

package projectiisjob

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/winprivate"
)

const stateFile = "iis-release.json"

func withState(ctx context.Context, root *os.Root, owner projectfilejob.Owner, scope projectiis.Scope, init bool, fn func(*state, recorder) error) error {
	tree, err := winprivate.OpenMachineTree(root)
	if err != nil {
		return err
	}
	defer tree.Close()
	lock, err := tree.Lock(ctx, "iis-release.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	hash, err := scope.Digest()
	if err != nil {
		return err
	}
	var j state
	raw, err := tree.ReadFile(stateFile, 512<<10)
	first := errors.Is(err, fs.ErrNotExist) && init
	if first {
		j = state{Owner: owner, ScopeSHA256: hash}
	} else if err != nil {
		return err
	} else if json.Unmarshal(raw, &j) != nil {
		return ErrConflict
	}
	if !j.matches(scope, owner) {
		return ErrConflict
	}
	save := func(v state) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if first {
			first = false
			return tree.CreateAtomicFile(stateFile, raw)
		}
		return tree.ReplaceFile(stateFile, raw)
	}
	if init && !j.Provisioned {
		public, err := os.OpenRoot(scope.Site.PhysicalPath)
		if err != nil {
			return err
		}
		defer public.Close()
		pubTree, err := winprivate.OpenPublicationRoot(public)
		if err != nil {
			return err
		}
		defer pubTree.Close()
		bootstrap := scope.Site
		bootstrap.PhysicalPath = filepath.Join(root.Name(), "bootstrap")
		if first {
			folder, err := tree.CreateDirectory("bootstrap")
			if scope.AdoptExisting && errors.Is(err, fs.ErrExist) {
				folder, err = tree.OpenDirectory("bootstrap")
			}
			if err != nil {
				return err
			}
			names, err := folder.Names(1)
			if err != nil || len(names) != 0 {
				folder.Close()
				return ErrConflict
			}
			if err = folder.Close(); err != nil {
				return err
			}
			if err = save(j); err != nil {
				return err
			}
			if !scope.AdoptExisting {
				if _, err = projectiis.Install(ctx, bootstrap); err != nil {
					return err
				}
				j.Installed = true
				if err = save(j); err != nil {
					return err
				}
			}
		}
		if !j.Installed && !scope.AdoptExisting {
			return ErrConflict
		}
		// If installation was interrupted, resume only from the exact stopped
		// configuration. Never replay an uncertain installation.
		result, err := projectiis.Inspect(ctx, bootstrap)
		if err != nil || result.SiteState != "Stopped" || result.PoolState != "Stopped" {
			return ErrConflict
		}
		sid, err := projectiis.ApplicationSID(ctx, bootstrap)
		if err != nil {
			return err
		}
		binding := projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: owner.ProjectID, UnitID: owner.UnitID}, ReaderSID: sid}
		if err = projectpublish.InitWindows(ctx, public, binding); err != nil {
			return err
		}
		j.Provisioned = true
		if err = save(j); err != nil {
			return err
		}
	}
	if !j.Provisioned {
		return ErrConflict
	}
	return fn(&j, save)
}

func Check(ctx context.Context, root *os.Root, o projectfilejob.Owner, s projectiis.Scope, init bool) error {
	return withState(ctx, root, o, s, init, func(*state, recorder) error { return nil })
}

func siteFor(root *os.Root, scope projectiis.Scope, v *installed) projectiis.Spec {
	site := scope.Site
	site.PhysicalPath = filepath.Join(root.Name(), "bootstrap")
	if v != nil {
		r := v.Publication
		site.PhysicalPath = filepath.Join(scope.Site.PhysicalPath, r.Binding.Directory(), r.Directory(), "payload")
	}
	return site
}

func verify(ctx context.Context, root, public *os.Root, s projectiis.Scope, v *installed) error {
	if v == nil {
		return ErrConflict
	}
	if _, err := projectpublish.VerifyWindows(ctx, public, v.Publication); err != nil {
		return err
	}
	site := siteFor(root, s, v)
	result, err := projectiis.Inspect(ctx, site)
	if err != nil || result.SiteState != "Started" || result.PoolState != "Started" || result.UsesVirtualDirectoryCredentials {
		return ErrConflict
	}
	sid, err := projectiis.ApplicationSID(ctx, site)
	if err != nil || sid != v.Publication.Binding.ReaderSID {
		return ErrConflict
	}
	if result.AnonymousIdentity == "unavailable" {
		return projectprocess.ErrHealth
	}
	if s.Mode == "iis-static" && !result.PoolReadsAnonymousContent() {
		return ErrConflict
	}
	return healthy(ctx, s, v.Health)
}

func Execute(ctx context.Context, root *os.Root, o projectfilejob.Owner, s projectiis.Scope, q projectrunner.FileRequest, g projectrunner.FileGrant, data []byte) (out projectrunner.FileReceipt, err error) {
	err = withState(ctx, root, o, s, false, func(j *state, save recorder) error {
		now := time.Now().UTC()
		if !j.admits(s, q) || q.Authorize(now, g) != nil || int64(len(data)) != q.ArtifactSize {
			return ErrConflict
		}
		if s.Mode == "iis-proxy" && projectiis.VerifyProxyPackage(s.Site.UpstreamPort, data) != nil {
			return projectiis.ErrInvalid
		}
		public, e := os.OpenRoot(s.Site.PhysicalPath)
		if e != nil {
			return e
		}
		defer public.Close()
		previous := siteFor(root, s, j.Current)
		observed, e := projectiis.InspectForActivation(ctx, previous)
		if e != nil || observed.UsesVirtualDirectoryCredentials || s.Mode == "iis-static" && !observed.PoolReadsAnonymousContent() {
			return ErrConflict
		}
		if j.Current == nil && (observed.SiteState != "Stopped" || observed.PoolState != "Stopped") {
			return ErrConflict
		}
		if j.Current != nil {
			if e = verify(ctx, root, public, s, j.Current); e != nil {
				return e
			}
		}
		sid, e := projectiis.ApplicationSID(ctx, previous)
		if e != nil {
			return e
		}
		j.StartedAt, j.Epoch, j.RequestSHA256, j.Receipt = now, q.Binding.LeaseEpoch, g.RequestSHA256, nil
		if e = save(*j); e != nil {
			return e
		}
		candidate, e := projectfiles.Stage(ctx, root, projectfiles.Input{AttemptID: q.Binding.RequestID, ArtifactSHA256: q.ArtifactSHA256}, data)
		if e != nil {
			return e
		}
		binding := projectpublish.WindowsBinding{Owner: projectfiles.ReleaseOwner{ProjectID: o.ProjectID, UnitID: o.UnitID}, ReaderSID: sid}
		published, e := projectpublish.PublishWindows(ctx, public, root, binding, candidate)
		if e != nil {
			return e
		}
		j.Candidate = &installed{published, q.IIS.Health}
		if e = save(*j); e != nil {
			return e
		}
		next := siteFor(root, s, j.Candidate)
		if _, e = projectiis.StopForActivation(ctx, previous); e != nil {
			return e
		}
		if _, e = projectiis.Replace(ctx, previous, next); e != nil {
			return e
		}
		if _, e = projectiis.Start(ctx, next); e != nil {
			return e
		}
		if e = verify(ctx, root, public, s, j.Candidate); e != nil {
			if !errors.Is(e, projectprocess.ErrHealth) || ctx.Err() != nil {
				return e
			}
			if _, e = projectiis.Stop(ctx, next); e != nil {
				return e
			}
			if _, e = projectiis.Replace(ctx, next, previous); e != nil {
				return e
			}
			if j.Current != nil {
				if _, e = projectiis.Start(ctx, previous); e != nil {
					return e
				}
				if e = verify(ctx, root, public, s, j.Current); e != nil {
					return e
				}
			}
			result, inspectErr := projectiis.Inspect(ctx, previous)
			if inspectErr != nil || j.Current == nil && (result.SiteState != "Stopped" || result.PoolState != "Stopped") {
				return ErrConflict
			}
			reason, current := "health_failed_removed", ""
			if j.Current != nil {
				reason, current = "health_failed_rolled_back", j.Current.Publication.Source.ArtifactSHA256
			}
			r := projectrunner.FileReceipt{Binding: q.Binding, RequestSHA256: j.RequestSHA256, State: projectrunner.Failed, Reason: reason, CurrentArtifactSHA256: current, Revision: q.ExpectedRevision + 1, ManifestSHA256: candidate.ManifestSHA256, StartedAt: j.StartedAt, FinishedAt: time.Now().UTC()}
			if e = r.Validate(q); e != nil {
				return e
			}
			j.FailedCandidates = append(j.FailedCandidates, *j.Candidate)
			j.Revision, j.Candidate, j.Receipt = r.Revision, nil, &r
			if e = save(*j); e != nil {
				return e
			}
			out = r
			return nil
		}
		out, e = j.success(q, false, prune(ctx, root, public, j, q, save), save)
		return e
	})
	return out, err
}

func Confirm(ctx context.Context, root *os.Root, o projectfilejob.Owner, s projectiis.Scope, q projectrunner.FileRequest, complete bool) (out projectrunner.FileReceipt, err error) {
	err = withState(ctx, root, o, s, false, func(j *state, save recorder) error {
		hash, e := q.Digest()
		if e != nil || hash != j.RequestSHA256 || q.IIS == nil || q.IIS.ScopeSHA256 != j.ScopeSHA256 {
			return ErrConflict
		}
		public, e := os.OpenRoot(s.Site.PhysicalPath)
		if e != nil {
			return e
		}
		defer public.Close()
		if j.Receipt != nil {
			if e = j.Receipt.Validate(q); e != nil {
				return e
			}
			if j.Current == nil {
				v, err := projectiis.Inspect(ctx, siteFor(root, s, nil))
				if err != nil || j.Receipt.State != projectrunner.Failed || v.SiteState != "Stopped" || v.PoolState != "Stopped" {
					return ErrConflict
				}
			} else if e = verify(ctx, root, public, s, j.Current); e != nil {
				return e
			}
			out = *j.Receipt
			return nil
		}
		if !complete || j.Candidate == nil {
			return ErrConflict
		}
		if e = verify(ctx, root, public, s, j.Candidate); e != nil {
			return e
		}
		out, e = j.success(q, true, prune(ctx, root, public, j, q, save), save)
		return e
	})
	return out, err
}
