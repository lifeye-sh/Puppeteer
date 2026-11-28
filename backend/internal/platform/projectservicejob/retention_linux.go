//go:build linux

package projectservicejob

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
	"puppeteer/backend/internal/platform/projectsystemd"
)

func removeRetired(ctx context.Context, root *os.Root, s Scope, v Version) error {
	// This helper is called only for the journal's durably persisted PendingPrune.
	if !v.valid(s) {
		return ErrInvalid
	}
	if v.Spec.EnvironmentFile != "" && v.Spec.EnvironmentFile != filepath.Join(root.Name(), "environment-"+versionID(v)+".env") {
		return ErrScope
	}
	published, e := os.OpenRoot(filepath.Join(s.PublicationParent, s.binding().Directory()))
	if e != nil {
		return e
	}
	defer published.Close()
	if e = projectpublish.RemoveRetired(ctx, published, v.Publication); e != nil {
		return e
	}
	candidates, e := root.OpenRoot("candidates")
	if e != nil {
		return e
	}
	defer candidates.Close()
	dir, e := candidates.Open(".")
	if e != nil {
		return e
	}
	defer dir.Close()
	if e = private(dir, true); e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = candidates.RemoveAll("stage-" + versionID(v)); e != nil {
		return e
	}
	if e = dir.Sync(); e != nil {
		return e
	}
	if v.Spec.EnvironmentFile != "" {
		e = root.Remove("environment-" + versionID(v) + ".env")
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	parent, e := root.Open(".")
	if e != nil {
		return e
	}
	defer parent.Close()
	return parent.Sync()
}
func verifyRetirement(ctx context.Context, root *os.Root, s Scope, v Version) error {
	if e := (nativeDriver{}).Verify(ctx, s, v); e != nil {
		return e
	}
	candidates, e := root.OpenRoot("candidates")
	if e != nil {
		return e
	}
	defer candidates.Close()
	_, e = projectfiles.Verify(ctx, candidates, v.Publication.Source)
	return e
}
func pruneVersions(ctx context.Context, root *os.Root, dir *os.File, j *journal, retain int, guard func() error) error {
	return pruneWith(ctx, root, dir, j, retain, guard, verifyRetirement, removeRetired)
}
func pruneWith(ctx context.Context, root *os.Root, dir *os.File, j *journal, retain int, guard func() error, verify func(context.Context, *os.Root, Scope, Version) error, remove func(context.Context, *os.Root, Scope, Version) error) error {
	if retain < 1 || retain > 20 || guard == nil || j.validate(j.Scope) != nil || len(j.Records) == 0 {
		return ErrInvalid
	}
	last := j.Records[len(j.Records)-1]
	if last.State != projectrunner.Succeeded || last.Current == nil || last.Installed == nil {
		return ErrUnknown
	}
	check := func() error {
		if e := guard(); e != nil {
			return e
		}
		if e := (nativeDriver{}).Verify(ctx, j.Scope, *last.Installed); e != nil {
			return e
		}
		state, e := projectsystemd.Inspect(ctx, last.Installed.Definition)
		if e != nil {
			return e
		}
		if state.ActiveState != "active" || state.MainPID == 0 || state.Job != "" || state.NeedDaemonReload {
			return ErrConflict
		}
		return nil
	}
	if e := check(); e != nil {
		return e
	}
	keep := protectedVersions(*j, retain)
	done := map[string]bool{}
	for _, id := range j.PrunedIDs {
		done[id] = true
	}
	// Finish prior intents first; partial removal is allowed only for those IDs.
	finish := func() error {
		for len(j.PendingPrune) > 0 {
			v := j.PendingPrune[0]
			id := versionID(v)
			if keep[id] {
				return ErrConflict
			}
			if e := check(); e != nil {
				return e
			}
			if e := remove(ctx, root, j.Scope, v); e != nil {
				return e
			}
			j.PendingPrune = j.PendingPrune[1:]
			j.PrunedIDs = append(j.PrunedIDs, id)
			done[id] = true
			if e := save(root, dir, *j, false); e != nil {
				return e
			}
		}
		return nil
	}
	if e := finish(); e != nil {
		return e
	}
	for _, r := range j.Records {
		if r.Desired == nil {
			continue
		}
		v := *r.Desired
		id := versionID(v)
		if keep[id] || done[id] {
			continue
		}
		if e := check(); e != nil {
			return e
		}
		if e := verify(ctx, root, j.Scope, v); e != nil {
			return e
		}
		j.PendingPrune = append(j.PendingPrune, v)
		if e := save(root, dir, *j, false); e != nil {
			return e
		}
		if e := finish(); e != nil {
			return e
		}
	}
	return nil
}
