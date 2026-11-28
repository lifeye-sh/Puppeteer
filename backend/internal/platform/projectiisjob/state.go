// Package projectiisjob publishes immutable payloads to a locally registered IIS site.
package projectiisjob

import (
	"context"
	"errors"
	"time"

	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectiis"
	"puppeteer/backend/internal/platform/projectprocess"
	"puppeteer/backend/internal/platform/projectpublish"
	"puppeteer/backend/internal/platform/projectrunner"
)

var ErrConflict = errors.New("IIS deployment requires inspection")

type installed struct {
	Publication projectpublish.WindowsReceipt
	Health      projectprocess.Health
}
type siteOperation struct {
	Request      projectrunner.FileOperation
	SourceSHA256 string
	StopObserved bool
	Result       *projectrunner.FileOperationResult
}
type state struct {
	Operation        *siteOperation
	Owner            projectfilejob.Owner
	ScopeSHA256      string
	Provisioned      bool
	Installed        bool
	Revision         int64
	Epoch            int64
	RequestSHA256    string
	StartedAt        time.Time
	Current          *installed
	Candidate        *installed
	History          []installed
	FailedCandidates []installed
	Retiring         *installed
	Receipt          *projectrunner.FileReceipt
}

func (j state) matches(scope projectiis.Scope, owner projectfilejob.Owner) bool {
	hash, err := scope.Digest()
	return err == nil && j.Owner == owner && owner.ProjectID == scope.Site.Identity.ProjectID && owner.UnitID == scope.Site.Identity.UnitID && j.ScopeSHA256 == hash
}

func (j state) admits(scope projectiis.Scope, q projectrunner.FileRequest) bool {
	b, o := q.Binding, j.Owner
	if j.Operation != nil && j.Operation.Result == nil || !j.Provisioned || q.Validate() != nil || q.IIS == nil || q.IIS.ScopeSHA256 != j.ScopeSHA256 || j.Revision != q.ExpectedRevision || j.Epoch >= b.LeaseEpoch || j.RequestSHA256 != "" && j.Receipt == nil {
		return false
	}
	_, err := scope.HealthHost(q.IIS.Health)
	return err == nil && b.ProjectID == o.ProjectID && q.UnitID == o.UnitID && b.TargetID == o.TargetID && b.RunnerID == o.RunnerID
}

// An interrupted mutation leaves its intent on disk. Reconciliation observes
// the definition, content ACL and application health; it never starts a site.
type recorder func(state) error

func (j *state) success(q projectrunner.FileRequest, confirmed bool, retention string, save recorder) (projectrunner.FileReceipt, error) {
	var r projectrunner.FileReceipt
	if j.Candidate == nil {
		return r, ErrConflict
	}
	now := time.Now().UTC()
	r = projectrunner.FileReceipt{Binding: q.Binding, RequestSHA256: j.RequestSHA256, State: projectrunner.Succeeded, Revision: q.ExpectedRevision + 1, ManifestSHA256: j.Candidate.Publication.Source.ManifestSHA256, StartedAt: j.StartedAt}
	if confirmed {
		r.ConfirmedAt = now
	} else {
		r.FinishedAt = now
	}
	r.Retention = retention
	if err := r.Validate(q); err != nil {
		return projectrunner.FileReceipt{}, err
	}
	if j.Current != nil && (len(j.History) == 0 || j.History[len(j.History)-1].Publication.Source.AttemptID != j.Current.Publication.Source.AttemptID) {
		j.History = append(j.History, *j.Current)
	}
	j.Revision, j.Receipt, j.Current, j.Candidate = r.Revision, &r, j.Candidate, nil
	if err := save(*j); err != nil {
		return projectrunner.FileReceipt{}, err
	}
	return r, nil
}

func healthy(ctx context.Context, scope projectiis.Scope, h projectprocess.Health) error {
	host, err := scope.HealthHost(h)
	if err != nil {
		return err
	}
	return projectprocess.WaitHealthyHost(ctx, h, host)
}
