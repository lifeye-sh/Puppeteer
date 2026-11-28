package projectwindowsjob

import (
	"context"
	"puppeteer/backend/internal/platform/projectrunner"
	"slices"
)

func versionID(v Version) string { return v.Publication.Source.AttemptID }
func protectedVersions(j View, retain int) map[string]bool {
	keep := map[string]bool{}
	if len(j.Records) == 0 {
		return keep
	}
	last := j.Records[len(j.Records)-1]
	if last.Installed != nil {
		keep[versionID(*last.Installed)] = true
	}
	if last.Current != nil {
		keep[versionID(*last.Current)] = true
	}
	previous := false
	for i := len(j.Records) - 1; i >= 0; i-- {
		r := j.Records[i]
		id := versionID(r.Request.Desired)
		if retain > 0 {
			keep[id] = true
			retain--
		}
		if !previous && r.Current != nil && last.Current != nil && versionID(*r.Current) != versionID(*last.Current) {
			keep[versionID(*r.Current)] = true
			previous = true
		}
	}
	return keep
}

type retirementDriver interface {
	healthy(context.Context, Version) error
	verifyRetired(context.Context, Version) error
	removeRetired(context.Context, Version) error
}

// The caller holds the unit execution lock. Intent commits before deletion.
// An expired/unknown run never starts retirement. A later healthy deployment
// may finish removal interrupted after verification of the immutable version.
func retireVersions(ctx context.Context, s Scope, jobs storage, record Record, d retirementDriver, guard func(context.Context) error) (Record, error) {
	if record.State != projectrunner.Succeeded || record.Request.Desired.RetainVersions == 0 {
		return record, nil
	}
	j, e := jobs.load()
	if e != nil {
		return record, e
	}
	if e = j.validate(s); e != nil {
		return record, e
	}
	n := len(j.Records) - 1
	if n < 0 || j.Records[n].RequestSHA256 != record.RequestSHA256 {
		return record, nil
	}
	if j.Records[n].Retention == "complete" {
		return j.Records[n], nil
	}
	if j.Records[n].Current == nil || j.Records[n].Installed == nil {
		return record, ErrUnknown
	}
	live := *j.Records[n].Current
	check := func() error {
		if e := ctx.Err(); e != nil {
			return e
		}
		if e := guard(ctx); e != nil {
			return e
		}
		return d.healthy(ctx, live)
	}
	if e = check(); e != nil {
		return record, e
	}
	keep := protectedVersions(j, record.Request.Desired.RetainVersions)
	for _, r := range j.Records {
		v := r.Request.Desired
		id := versionID(v)
		pending := j.PendingPrune == id
		if slices.Contains(j.Pruned, id) || !pending && keep[id] {
			continue
		}
		if id == versionID(live) || id == versionID(*j.Records[n].Installed) {
			return record, ErrConflict
		}
		if !pending && j.PendingPrune != "" {
			continue
		}
		if e = check(); e != nil {
			return record, e
		}
		if !pending {
			if e = d.verifyRetired(ctx, v); e != nil {
				return record, e
			}
			if e = guard(ctx); e != nil {
				return record, e
			}
			j.PendingPrune = id
			if e = jobs.save(j); e != nil {
				return record, e
			}
		}
		if e = d.removeRetired(ctx, v); e != nil {
			return record, e
		}
		j.PendingPrune = ""
		j.Pruned = append(j.Pruned, id)
		if e = jobs.save(j); e != nil {
			return record, e
		}
	}
	if j.PendingPrune != "" {
		return record, ErrConflict
	}
	// A prior partial intent can be newer than a version that became eligible
	// after a policy change. Process that version on the next healthy deployment.
	for _, r := range j.Records {
		id := versionID(r.Request.Desired)
		if !keep[id] && !slices.Contains(j.Pruned, id) {
			return record, ErrConflict
		}
	}
	j.Records[n].Retention = "complete"
	if e = jobs.save(j); e != nil {
		return record, e
	}
	return j.Records[n], nil
}
