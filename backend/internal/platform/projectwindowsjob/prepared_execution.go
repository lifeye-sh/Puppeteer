package projectwindowsjob

import (
	"context"
	"puppeteer/backend/internal/platform/projectrunner"
)

// PreparedExecution accepts immutable preparation identifiers only. Paths,
// native service definitions and program/environment content are never remote
// execution inputs; they must already exist in the local preparation journal.
type PreparedExecution struct {
	Preparation    PreparationQuery `json:"preparation"`
	ConfigSHA256   string           `json:"configSha256"`
	ManifestSHA256 string           `json:"manifestSha256"`
}

func (q PreparedExecution) Validate(s Scope) error {
	if s.EnvironmentOnly() {
		return ErrInvalid
	}
	if q.Preparation.Validate(s) != nil || !hashOK(q.ConfigSHA256) || !hashOK(q.ManifestSHA256) {
		return ErrInvalid
	}
	return nil
}
func (r PreparedReceipt) Execution(q PrepareRequest, s Scope) (PreparedExecution, error) {
	if s.EnvironmentOnly() {
		return PreparedExecution{}, ErrInvalid
	}
	if err := r.Validate(s, q); err != nil {
		return PreparedExecution{}, err
	}
	return PreparedExecution{q.Query(), r.ConfigSHA256, r.ManifestSHA256}, nil
}
func (q PreparedExecution) matches(r Record) bool {
	return r.PreparationSHA256 == q.Preparation.RequestSHA256 && r.Request.Files == q.Preparation.Files && r.Request.Desired.ConfigSHA256 == q.ConfigSHA256 && r.Request.Desired.Publication.ManifestSHA256 == q.ManifestSHA256
}
func findPreparedExecution(s Scope, q PreparedExecution, j View) (Record, error) {
	if q.Validate(s) != nil || j.validate(s) != nil {
		return Record{}, ErrInvalid
	}
	for _, r := range j.Records {
		if r.Request.Files.Binding.RequestID == q.Preparation.Files.Binding.RequestID {
			if !q.matches(r) {
				return Record{}, ErrConflict
			}
			return r, nil
		}
	}
	return Record{}, ErrConflict
}
func executePrepared(ctx context.Context, s Scope, q PreparedExecution, jobs storage, preparations preparationStore, d driver, authorize func(context.Context) error) (Record, error) {
	if q.Validate(s) != nil || authorize == nil {
		return Record{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if err := authorize(ctx); err != nil {
		return Record{}, err
	}
	j, err := jobs.load()
	if err != nil {
		return Record{}, err
	}
	if err = j.validate(s); err != nil {
		return Record{}, err
	}
	// A consumed preparation slot may have been replaced. Exact historical
	// execution bindings remain usable for deduplication, never for new effects.
	for _, old := range j.Records {
		if old.Request.Files.Binding.RequestID == q.Preparation.Files.Binding.RequestID {
			if !q.matches(old) {
				return Record{}, ErrConflict
			}
			return apply(ctx, s, old.Request, jobs, d, authorize, q.Preparation.RequestSHA256)
		}
	}
	p, err := preparations.loadPreparation()
	if err != nil {
		return Record{}, err
	}
	if p.validate(s) != nil || p.Files != q.Preparation.Files || p.RequestSHA256 != q.Preparation.RequestSHA256 || p.State != "ready" || p.Desired == nil || p.Desired.ConfigSHA256 != q.ConfigSHA256 || p.Desired.Publication.ManifestSHA256 != q.ManifestSHA256 {
		return Record{}, ErrConflict
	}
	request := Request{Files: p.Files, Desired: *p.Desired}
	if err = preparationAllowsExecution(p, request); err != nil {
		return Record{}, err
	}
	return apply(ctx, s, request, jobs, d, authorize, q.Preparation.RequestSHA256)
}
func inspectPreparedExecution(ctx context.Context, s Scope, q PreparedExecution, jobs storage, authorize func(context.Context) error) (Record, error) {
	if q.Validate(s) != nil || authorize == nil {
		return Record{}, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if err := authorize(ctx); err != nil {
		return Record{}, err
	}
	j, err := jobs.load()
	if err != nil {
		return Record{}, err
	}
	r, err := findPreparedExecution(s, q, j)
	if err != nil {
		return Record{}, err
	}
	if err = authorize(ctx); err != nil {
		return Record{}, err
	}
	if err = ctx.Err(); err != nil {
		return Record{}, err
	}
	if r.State == projectrunner.Running {
		r.State = projectrunner.Unknown
	}
	return r, nil
}
