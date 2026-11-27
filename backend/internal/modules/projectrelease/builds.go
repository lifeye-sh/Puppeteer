package projectrelease

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectsource"
	"puppeteer/backend/internal/platform/secretbox"
	"strings"
	"time"
)

type BuildInput struct {
	CommitSHA      string `json:"commitSha,omitempty"`
	IdempotencyKey string `json:"idempotencyKey"`
	SourceVersion  int64  `json:"sourceVersion"`
}
type BuildRun struct {
	CommitSHA      string     `json:"commitSha,omitempty"`
	WorkflowSHA    string     `json:"workflowSha,omitempty"`
	ID             string     `json:"id"`
	SourceID       string     `json:"sourceId"`
	SourceVersion  int64      `json:"sourceVersion"`
	State          string     `json:"state"`
	QueueID        int64      `json:"queueId"`
	Number         int64      `json:"number"`
	Version        int64      `json:"version"`
	CancelAttempts int        `json:"cancelAttempts"`
	CancelAt       *time.Time `json:"cancelAt"`
	Quarantined    bool       `json:"quarantined"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

func (v BuildRun) Terminal() bool {
	return v.State == "succeeded" || v.State == "failed" || v.State == "cancelled" || v.State == "rejected"
}

type BuildList struct {
	Items     []BuildRun `json:"items"`
	Total     int        `json:"total"`
	PageSize  int        `json:"pageSize"`
	CanManage bool       `json:"canManage"`
}

const buildColumns = `id,source_id,source_version,state,queue_id,build_number,version,cancel_attempts,cancel_at,quarantined,created_at,updated_at,commit_sha,workflow_sha`

func scanBuild(r scanner) (BuildRun, error) {
	var v BuildRun
	e := r.Scan(&v.ID, &v.SourceID, &v.SourceVersion, &v.State, &v.QueueID, &v.Number, &v.Version, &v.CancelAttempts, &v.CancelAt, &v.Quarantined, &v.CreatedAt, &v.UpdatedAt, &v.CommitSHA, &v.WorkflowSHA)
	return v, e
}
func (s *Service) build(ctx context.Context, project, id string) (BuildRun, error) {
	if !ValidID(id) {
		return BuildRun{}, fault.Invalid
	}
	return scanBuild(s.db.Row(ctx, `SELECT `+buildColumns+` FROM release_build_runs WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id))
}
func (s *Service) BuildSource(ctx context.Context, actor, project, id string, version int64) (Source, error) {
	if e := s.editConfiguration(ctx, actor, project); e != nil {
		return Source{}, e
	}
	v, e := s.source(ctx, project, id)
	if e != nil {
		return v, e
	}
	if v.Kind != "jenkins" && (v.Kind != "github" || v.WorkflowFile == "") {
		return v, fault.Invalid
	}
	if !v.Enabled || v.Version != version {
		return v, fault.Conflict
	}
	return v, nil
}
func (s *Service) ExistingBuild(ctx context.Context, actor, project, source string, in BuildInput) (*BuildRun, error) {
	if !ValidID(in.IdempotencyKey) || in.SourceVersion < 1 || !ValidID(source) {
		return nil, fault.Invalid
	}
	if _, e := s.access(ctx, actor, project, true); e != nil {
		return nil, e
	}
	v, e := scanBuild(s.db.Row(ctx, `SELECT `+buildColumns+` FROM release_build_runs WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, project, actor, in.IdempotencyKey))
	if errors.Is(e, pgx.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if !strings.EqualFold(v.SourceID, source) || v.SourceVersion != in.SourceVersion || v.CommitSHA != in.CommitSHA {
		return nil, fault.Conflict
	}
	return &v, nil
}

// BeginBuild must commit with its audit BEFORE StartBuild performs any POST.
// An existing request never grants the caller permission to resend it.
func (s *Service) BeginBuild(ctx context.Context, actor, project, source string, in BuildInput, workflowSHA string) (BuildRun, bool, error) {
	old, e := s.ExistingBuild(ctx, actor, project, source, in)
	if e != nil {
		return BuildRun{}, false, e
	}
	if old != nil {
		return *old, false, nil
	}
	configured, e := s.BuildSource(ctx, actor, project, source, in.SourceVersion)
	if e != nil {
		return BuildRun{}, false, e
	}
	if configured.Kind == "github" {
		if !projectsource.ValidCommit(in.CommitSHA) || !projectsource.ValidCommit(workflowSHA) {
			return BuildRun{}, false, fault.Invalid
		}
	} else if in.CommitSHA != "" || workflowSHA != "" {
		return BuildRun{}, false, fault.Invalid
	}
	var count int
	if e = s.db.Row(ctx, `SELECT count(*) FROM release_build_runs WHERE project_id=$1`, project).Scan(&count); e != nil {
		return BuildRun{}, false, e
	}
	if count >= 1000 {
		return BuildRun{}, false, fault.Conflict
	}
	var busy bool
	if e = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_build_runs WHERE source_id=$1 AND state IN ('submitting','queued','running','unknown'))`, source).Scan(&busy); e != nil {
		return BuildRun{}, false, e
	}
	if busy {
		return BuildRun{}, false, fault.Conflict
	}
	v, e := scanBuild(s.db.Row(ctx, `INSERT INTO release_build_runs(project_id,source_id,source_version,actor_id,idempotency_key,commit_sha,workflow_sha) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+buildColumns, project, source, in.SourceVersion, actor, in.IdempotencyKey, in.CommitSHA, workflowSHA))
	return v, e == nil, e
}
func (s *Service) BuildRuns(ctx context.Context, actor, project, source string, page int) (BuildList, error) {
	out := BuildList{Items: []BuildRun{}, PageSize: 25}
	if page < 1 || page > 40 {
		return out, fault.Invalid
	}
	p, e := s.access(ctx, actor, project, false)
	if e != nil {
		return out, e
	}
	if _, e = s.source(ctx, project, source); e != nil {
		return out, e
	}
	out.CanManage = p.AccessRole != "viewer"
	if e = s.db.Row(ctx, `SELECT count(*) FROM release_build_runs WHERE project_id=$1 AND source_id=$2`, project, source).Scan(&out.Total); e != nil {
		return out, e
	}
	rows, e := s.db.Rows(ctx, `SELECT `+buildColumns+` FROM release_build_runs WHERE project_id=$1 AND source_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET $3`, project, source, (page-1)*25)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanBuild(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}

// Read/cancel operations may finish a disabled source or archived project. They
// still require current membership, enabled account/module and bound credentials.
func (s *Service) BuildAccess(ctx context.Context, actor, project, id string) (BuildRun, Source, error) {
	p, e := s.access(ctx, actor, project, true)
	if e != nil {
		return BuildRun{}, Source{}, e
	}
	if p.AccessRole == "viewer" {
		return BuildRun{}, Source{}, fault.Denied
	}
	v, e := s.build(ctx, project, id)
	if e != nil {
		return v, Source{}, e
	}
	if v.Quarantined {
		return v, Source{}, fault.Conflict
	}
	source, e := s.source(ctx, project, v.SourceID)
	return v, source, e
}
func (s *Service) BuildCredential(ctx context.Context, actor, project, id string, key []byte) ([]byte, error) {
	_, v, e := s.BuildAccess(ctx, actor, project, id)
	if e != nil {
		return nil, e
	}
	return s.decryptSource(ctx, project, v, key)
}
func (s *Service) PrepareBuildCredential(ctx context.Context, actor, project, id string, version int64, key []byte) ([]byte, error) {
	v, e := s.BuildSource(ctx, actor, project, id, version)
	if e != nil {
		return nil, e
	}
	return s.decryptSource(ctx, project, v, key)
}
func (s *Service) decryptSource(ctx context.Context, project string, v Source, key []byte) ([]byte, error) {
	var sealed []byte
	if e := s.db.Row(ctx, `SELECT sealed FROM release_project_secret_versions WHERE project_id=$1 AND secret_id=$2 AND version=$3`, project, v.SecretID, v.SecretVersion).Scan(&sealed); e != nil {
		return nil, e
	}
	plain, e := secretbox.Open(key, sealed, fmt.Sprintf("project-secret:%s:%s:%d", strings.ToLower(project), v.SecretID, v.SecretVersion))
	if e != nil {
		return nil, fault.Conflict
	}
	return plain, nil
}

// CommitBuildObservation uses current access and revision CAS. A slow query can
// never regress a newer terminal observation or undo a cancellation request.
func (s *Service) CommitBuildObservation(ctx context.Context, actor, project, id string, version int64, status projectsource.BuildStatus) (BuildRun, bool, error) {
	v, _, e := s.BuildAccess(ctx, actor, project, id)
	if e != nil {
		return v, false, e
	}
	if v.Version != version {
		return v, false, fault.Conflict
	}
	if v.Terminal() {
		return v, false, nil
	}
	switch status.State {
	case "unknown":
		if status.QueueID != v.QueueID || status.Number != v.Number {
			return v, false, fault.Invalid
		}
	case "queued", "running", "succeeded", "failed", "cancelled":
		if status.QueueID < 1 || status.QueueID > 9007199254740991 || status.Number < 0 || status.Number > 9007199254740991 || (status.State == "running" || status.State == "succeeded" || status.State == "failed") && status.Number < 1 {
			return v, false, fault.Invalid
		}
	default:
		return v, false, fault.Invalid
	}
	if v.QueueID > 0 && v.QueueID != status.QueueID || v.Number > 0 && v.Number != status.Number || v.Number > 0 && status.State == "queued" {
		return v, false, fault.Conflict
	}
	if v.State == status.State && v.QueueID == status.QueueID && v.Number == status.Number {
		return v, false, nil
	}
	v, e = scanBuild(s.db.Row(ctx, `UPDATE release_build_runs SET state=$3,queue_id=$4,build_number=$5,version=version+1,updated_at=clock_timestamp() WHERE project_id=$1 AND id=$2 RETURNING `+buildColumns, project, id, status.State, status.QueueID, status.Number))
	return v, e == nil, e
}
func (s *Service) RequestBuildCancel(ctx context.Context, actor, project, id string, version int64) (BuildRun, error) {
	v, _, e := s.BuildAccess(ctx, actor, project, id)
	if e != nil {
		return v, e
	}
	if v.Version != version || v.Terminal() || v.CancelAttempts >= 10 {
		return v, fault.Conflict
	}
	var now time.Time
	if e = s.db.Row(ctx, "SELECT clock_timestamp()").Scan(&now); e != nil {
		return v, e
	}
	if v.CancelAt != nil && now.Sub(*v.CancelAt) < 5*time.Second {
		return v, fault.Conflict
	}
	return scanBuild(s.db.Row(ctx, `UPDATE release_build_runs SET cancel_attempts=cancel_attempts+1,cancel_at=clock_timestamp(),version=version+1,updated_at=clock_timestamp() WHERE project_id=$1 AND id=$2 RETURNING `+buildColumns, project, id))
}
func (s *Service) QuarantineBuilds(ctx context.Context) error {
	if !s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	_, e := s.db.Exec(ctx, `UPDATE release_build_runs SET quarantined=true,state=CASE WHEN state IN ('submitting','queued','running') THEN 'unknown' ELSE state END,version=version+1,updated_at=clock_timestamp() WHERE NOT quarantined`)
	return e
}

// RecordBuildDispatch is internal receipt bookkeeping, including when the
// initiating identity has since been revoked. It cannot authorize any dispatch.
func (s *Service) RecordBuildDispatch(ctx context.Context, project, id string, queue int64) (BuildRun, bool, error) {
	return s.recordBuildDispatch(ctx, project, id, queue, false)
}
func (s *Service) RejectGitHubDispatch(ctx context.Context, project, id string) (BuildRun, bool, error) {
	return s.recordBuildDispatch(ctx, project, id, 0, true)
}
func (s *Service) recordBuildDispatch(ctx context.Context, project, id string, queue int64, rejected bool) (BuildRun, bool, error) {
	if !s.db.InTransaction(ctx) || !ValidID(project) || !ValidID(id) || queue < 0 || queue > 9007199254740991 {
		return BuildRun{}, false, fault.Invalid
	}
	var locked string
	if e := s.db.Row(ctx, "SELECT id FROM release_projects WHERE id=$1 FOR UPDATE", project).Scan(&locked); e != nil {
		return BuildRun{}, false, e
	}
	v, e := s.build(ctx, project, id)
	if e != nil {
		return v, false, e
	}
	if v.Quarantined || v.State != "submitting" {
		return v, false, nil
	}
	state := "unknown"
	if rejected {
		if v.CommitSHA == "" {
			return v, false, fault.Invalid
		}
		state = "rejected"
	}
	if queue > 0 {
		state = "queued"
	}
	v, e = scanBuild(s.db.Row(ctx, `UPDATE release_build_runs SET state=$3,queue_id=$4,version=version+1,updated_at=clock_timestamp() WHERE project_id=$1 AND id=$2 RETURNING `+buildColumns, project, id, state, queue))
	return v, e == nil, e
}
