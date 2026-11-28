//go:build linux

package projectfilejob

import (
	"context"
	"os"
	"puppeteer/backend/internal/platform/projectfiles"
	"puppeteer/backend/internal/platform/projectrunner"
)

// The outer job lock and inner release-selector lock cover different journals.
// Retain the prior rollback target as well as the current revision. An original
// ZIP remains pinned by the control-plane plan when a local copy is retired.
func pruneReleases(ctx context.Context, root *os.Root, dir *os.File, files *os.Root, j *journal, current Record, retain int) error {
	if current.Activation == nil || current.Candidate == nil || retain < 1 || retain > 20 {
		return ErrInvalid
	}
	if err := checkCurrent(root, current.Candidate); err != nil {
		return err
	}
	lastHealthy := -1
	for i := len(j.Records) - 2; i >= 0; i-- {
		if j.Records[i].State == projectrunner.Succeeded {
			lastHealthy = i
			break
		}
	}
	limit := len(j.Records) - max(2, retain)
	for i := range j.Records {
		r := &j.Records[i]
		// Finish already-authorized partial deletions even after a policy increase.
		if i == lastHealthy || i >= limit && r.Retirement != "retiring" || r.Retirement == "retired" {
			continue
		}
		if !r.terminal() || r.Candidate == nil || i >= len(j.Records)-2 {
			return ErrInvalid
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.Retirement == "" {
			if _, err := projectfiles.Verify(ctx, files, *r.Candidate); err != nil {
				return err
			}
			r.Retirement = "retiring"
			if err := save(root, dir, *j, false); err != nil {
				return err
			}
		}
		if err := projectfiles.RetireCandidate(ctx, files, j.Owner.releaseOwner(), *current.Candidate, *r.Candidate); err != nil {
			return err
		}
		r.Retirement = "retired"
		if err := save(root, dir, *j, false); err != nil {
			return err
		}
	}
	return nil
}
