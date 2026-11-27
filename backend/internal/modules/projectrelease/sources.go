package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectsource"
	"puppeteer/backend/internal/platform/secretbox"
	"strings"
	"time"
	"unicode/utf8"
)

type SourceInput struct {
	Name          string `json:"name"`
	ComponentID   string `json:"componentId"`
	Kind          string `json:"kind"`
	Endpoint      string `json:"endpoint"`
	Repository    string `json:"repository"`
	WorkflowFile  string `json:"workflowFile,omitempty"`
	WorkflowTag   string `json:"workflowTag,omitempty"`
	Job           string `json:"job"`
	Username      string `json:"username"`
	SecretID      string `json:"secretId"`
	SecretVersion int64  `json:"secretVersion"`
}
type Source struct {
	SourceInput
	ID        string    `json:"id"`
	Enabled   bool      `json:"enabled"`
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
}
type SourceList struct {
	Items     []Source `json:"items"`
	CanEdit   bool     `json:"canEdit"`
	CanImport bool     `json:"canImport"`
	MaxCount  int      `json:"maxCount"`
}

type SourceImport struct {
	ID         string                  `json:"id"`
	ArtifactID *string                 `json:"artifactId"`
	Selection  projectsource.Selection `json:"selection"`
	SHA256     string                  `json:"sha256"`
	CreatedAt  time.Time               `json:"createdAt"`
}
type SourceImports struct {
	Items    []SourceImport `json:"items"`
	Total    int            `json:"total"`
	PageSize int            `json:"pageSize"`
}

func (s *Service) SourceImports(ctx context.Context, actor, project, id string, page int) (SourceImports, error) {
	out := SourceImports{Items: []SourceImport{}, PageSize: 25}
	if page < 1 || page > 40 {
		return out, fault.Invalid
	}
	if _, err := s.access(ctx, actor, project, false); err != nil {
		return out, err
	}
	if _, err := s.source(ctx, project, id); err != nil {
		return out, err
	}
	if err := s.db.Row(ctx, "SELECT count(*) FROM release_source_imports WHERE project_id=$1 AND source_id=$2", project, id).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT id,artifact_id::text,selection,sha256,created_at FROM release_source_imports WHERE project_id=$1 AND source_id=$2 ORDER BY created_at DESC,id DESC LIMIT 25 OFFSET $3`, project, id, (page-1)*25)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item SourceImport
		var raw []byte
		if err = rows.Scan(&item.ID, &item.ArtifactID, &raw, &item.SHA256, &item.CreatedAt); err != nil {
			return out, err
		}
		if err = json.Unmarshal(raw, &item.Selection); err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

const sourceColumns = `id,name,component_id,kind,endpoint,repository,job,username,coalesce(secret_id::text,''),coalesce(secret_version,0),enabled,version,created_at,workflow_file,workflow_tag`

func scanSource(row scanner) (Source, error) {
	var v Source
	err := row.Scan(&v.ID, &v.Name, &v.ComponentID, &v.Kind, &v.Endpoint, &v.Repository, &v.Job, &v.Username, &v.SecretID, &v.SecretVersion, &v.Enabled, &v.Version, &v.CreatedAt, &v.WorkflowFile, &v.WorkflowTag)
	return v, err
}
func (s *Service) source(ctx context.Context, project, id string) (Source, error) {
	if !ValidID(id) {
		return Source{}, fault.Invalid
	}
	return scanSource(s.db.Row(ctx, `SELECT `+sourceColumns+` FROM release_sources WHERE project_id=$1 AND id=$2`, project, id))
}
func (s *Service) Sources(ctx context.Context, actor, project string) (SourceList, error) {
	out := SourceList{Items: []Source{}, MaxCount: 32}
	p, err := s.access(ctx, actor, project, false)
	if err != nil {
		return out, err
	}
	out.CanEdit = p.AccessRole == "owner" && !p.Archived
	out.CanImport = p.AccessRole != "viewer" && !p.Archived
	rows, err := s.db.Rows(ctx, `SELECT `+sourceColumns+` FROM release_sources WHERE project_id=$1 ORDER BY created_at DESC,id`, project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanSource(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func ValidateSource(in SourceInput) error {
	if strings.TrimSpace(in.Name) != in.Name || in.Name == "" || utf8.RuneCountInString(in.Name) > 120 || !utf8.ValidString(in.Name) || strings.ContainsAny(in.Name, "\r\n\x00") || !ValidID(in.ComponentID) {
		return fault.Invalid
	}
	sel := projectsource.Selection{Repository: in.Repository, Job: in.Job, RunID: 1, SHA256: strings.Repeat("a", 64)}
	if in.WorkflowFile != "" || in.WorkflowTag != "" {
		if in.Kind != "github" || in.SecretID == "" || !projectsource.ValidWorkflow(in.WorkflowFile, in.WorkflowTag) {
			return fault.Invalid
		}
	}
	if in.Kind == "github" {
		sel.ArtifactID = 1
		sel.CommitSHA = strings.Repeat("a", 40)
		if in.Endpoint != "https://api.github.com" || in.Username != "" {
			return fault.Invalid
		}
	} else {
		sel.ArtifactPath = "app.zip"
		if in.Username == "" || in.SecretID == "" {
			return fault.Invalid
		}
		c, err := projectsource.NewJenkins(in.Endpoint, in.Username, "validation", true)
		if err != nil {
			return fault.Invalid
		}
		c.Close()
	}
	if sel.Validate(in.Kind) != nil {
		return fault.Invalid
	}
	if in.SecretID == "" && in.SecretVersion != 0 || in.SecretID != "" && (!ValidID(in.SecretID) || in.SecretVersion < 1) {
		return fault.Invalid
	}
	return nil
}
func (s *Service) CreateSource(ctx context.Context, actor, project string, in SourceInput) (Source, error) {
	if err := s.secretOwner(ctx, actor, project); err != nil {
		return Source{}, err
	}
	if err := ValidateSource(in); err != nil {
		return Source{}, err
	}
	if _, err := s.component(ctx, project, in.ComponentID); err != nil {
		return Source{}, err
	}
	var count int
	if err := s.db.Row(ctx, "SELECT count(*) FROM release_sources WHERE project_id=$1", project).Scan(&count); err != nil {
		return Source{}, err
	}
	if count >= 32 {
		return Source{}, fault.Conflict
	}
	if in.SecretID != "" {
		if err := s.checkSecretReference(ctx, project, in.SecretID, in.SecretVersion, fault.Invalid, "legacy", "external"); err != nil {
			return Source{}, err
		}
	}
	return scanSource(s.db.Row(ctx, `INSERT INTO release_sources(project_id,name,component_id,kind,endpoint,repository,job,username,secret_id,secret_version,workflow_file,workflow_tag) VALUES($1,$2,$3,$4,$5,$6,$7,$8,NULLIF($9,'')::uuid,NULLIF($10,0),$11,$12) RETURNING `+sourceColumns, project, in.Name, in.ComponentID, in.Kind, in.Endpoint, in.Repository, in.Job, in.Username, in.SecretID, in.SecretVersion, in.WorkflowFile, in.WorkflowTag))
}
func (s *Service) EnableSource(ctx context.Context, actor, project, id string, version int64, enabled bool) (Source, error) {
	if err := s.secretOwner(ctx, actor, project); err != nil {
		return Source{}, err
	}
	v, err := s.source(ctx, project, id)
	if err != nil {
		return v, err
	}
	if version != v.Version {
		return Source{}, fault.Conflict
	}
	return scanSource(s.db.Row(ctx, `UPDATE release_sources SET enabled=$3,version=version+1 WHERE project_id=$1 AND id=$2 RETURNING `+sourceColumns, project, id, enabled))
}

type SourceImportInput struct {
	IdempotencyKey string                  `json:"idempotencyKey"`
	SourceVersion  int64                   `json:"sourceVersion"`
	Version        string                  `json:"version"`
	TargetOS       string                  `json:"targetOS"`
	TargetArch     string                  `json:"targetArch"`
	Selection      projectsource.Selection `json:"selection"`
}

func importDigest(id string, in SourceImportInput) string {
	id = strings.ToLower(id)
	in.IdempotencyKey = strings.ToLower(in.IdempotencyKey)
	raw, _ := json.Marshal(struct {
		Source string
		Input  SourceImportInput
	}{id, in})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func (s *Service) ImportSource(ctx context.Context, actor, project, id string, in SourceImportInput) (Source, error) {
	if err := s.editConfiguration(ctx, actor, project); err != nil {
		return Source{}, err
	}
	v, err := s.source(ctx, project, id)
	if err != nil {
		return v, err
	}
	if !v.Enabled || v.Version != in.SourceVersion {
		return Source{}, fault.Conflict
	}
	if !ValidID(in.IdempotencyKey) || in.Selection.Validate(v.Kind) != nil || in.Selection.Repository != v.Repository || in.Selection.Job != v.Job {
		return Source{}, fault.Invalid
	}
	if in.Selection.BuildID != "" {
		run, err := s.build(ctx, project, in.Selection.BuildID)
		if err != nil {
			return Source{}, err
		}
		if run.SourceID != v.ID || run.Quarantined || run.State != "succeeded" || run.Number != in.Selection.RunID || run.CommitSHA != in.Selection.CommitSHA || run.WorkflowSHA != in.Selection.WorkflowSHA {
			return Source{}, fault.Conflict
		}
	}
	if err = ValidateArtifactInput(ArtifactInput{ComponentID: v.ComponentID, Version: in.Version, TargetOS: in.TargetOS, TargetArch: in.TargetArch, SHA256: in.Selection.SHA256}, "import.zip"); err != nil {
		return Source{}, err
	}
	return v, nil
}

// SourceCredential is internal only. The caller must clear the returned bytes;
// no API exposes these bytes or accepts a destination not bound to this source.
func (s *Service) SourceCredential(ctx context.Context, actor, project, id string, in SourceImportInput, key []byte) ([]byte, error) {
	v, err := s.ImportSource(ctx, actor, project, id, in)
	if err != nil || v.SecretID == "" {
		return nil, err
	}
	return s.openProjectSecret(ctx, project, v.SecretID, v.SecretVersion, key)
}

func (s *Service) openProjectSecret(ctx context.Context, project, secret string, version int64, key []byte) ([]byte, error) {
	var sealed []byte
	if err := s.db.Row(ctx, `SELECT sealed FROM release_project_secret_versions WHERE project_id=$1 AND secret_id=$2 AND version=$3`, project, secret, version).Scan(&sealed); err != nil {
		return nil, err
	}
	plain, err := secretbox.Open(key, sealed, fmt.Sprintf("project-secret:%s:%s:%d", strings.ToLower(project), strings.ToLower(secret), version))
	if err != nil {
		return nil, fault.Conflict
	}
	return plain, nil
}
func (s *Service) ImportedArtifact(ctx context.Context, actor, project, id string, in SourceImportInput) (*Artifact, error) {
	if _, err := s.ImportSource(ctx, actor, project, id, in); err != nil {
		return nil, err
	}
	var artifact *string
	var hash string
	err := s.db.Row(ctx, `SELECT artifact_id::text,request_sha256 FROM release_source_imports WHERE project_id=$1 AND actor_id=$2 AND idempotency_key=$3`, project, actor, in.IdempotencyKey).Scan(&artifact, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if hash != importDigest(id, in) || artifact == nil {
		return nil, fault.Conflict
	}
	v, err := scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 AND a.id=$2`, project, *artifact))
	return &v, err
}
func (s *Service) CommitImport(ctx context.Context, actor, project, id string, in SourceImportInput, material projectsource.Material, info ArchiveInfo) (Artifact, bool, error) {
	v, err := s.ImportSource(ctx, actor, project, id, in)
	if err != nil {
		return Artifact{}, false, err
	}
	existing, err := s.ImportedArtifact(ctx, actor, project, id, in)
	if err != nil {
		return Artifact{}, false, err
	}
	if existing != nil {
		return *existing, false, nil
	}
	if material.SourceKind != v.Kind || material.Selection != in.Selection || material.SHA256 != in.Selection.SHA256 || info.SHA256 != material.SHA256 {
		return Artifact{}, false, fault.Conflict
	}
	var count int
	if err = s.db.Row(ctx, "SELECT count(*) FROM release_source_imports WHERE project_id=$1", project).Scan(&count); err != nil {
		return Artifact{}, false, err
	}
	if count >= 1000 {
		return Artifact{}, false, fault.Conflict
	}
	artifact, err := s.CreateArtifact(ctx, actor, project, "import.zip", ArtifactInput{ComponentID: v.ComponentID, Version: in.Version, TargetOS: in.TargetOS, TargetArch: in.TargetArch, SHA256: material.SHA256}, material.Data, info)
	if err != nil {
		return Artifact{}, false, err
	}
	selection, _ := json.Marshal(in.Selection)
	_, err = s.db.Exec(ctx, `INSERT INTO release_source_imports(project_id,source_id,actor_id,idempotency_key,request_sha256,artifact_id,selection,sha256) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, project, id, actor, in.IdempotencyKey, importDigest(id, in), artifact.ID, selection, artifact.SHA256)
	return artifact, err == nil, err
}
