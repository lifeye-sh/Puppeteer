package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"regexp"
	"strings"
	"time"
)

type ArtifactInput struct {
	ComponentID string `json:"componentId"`
	Version     string `json:"version"`
	TargetOS    string `json:"targetOS"`
	TargetArch  string `json:"targetArch"`
	SHA256      string `json:"sha256"`
}
type Artifact struct {
	ArtifactInput
	ID               string          `json:"id"`
	Filename         string          `json:"filename"`
	Size             int64           `json:"size"`
	ExpandedSize     int64           `json:"expandedSize"`
	EntryCount       int             `json:"entryCount"`
	CreatedAt        time.Time       `json:"createdAt"`
	ContentAvailable bool            `json:"contentAvailable"`
	ReferenceCount   int             `json:"referenceCount"`
	PlatformReport   *PlatformReport `json:"platformReport"`
	PrunedIDs        []string        `json:"-"`
}
type Artifacts struct {
	Items        []Artifact `json:"items"`
	CanEdit      bool       `json:"canEdit"`
	UsedBytes    int64      `json:"usedBytes"`
	MaxBytes     int64      `json:"maxBytes"`
	MaxFileBytes int64      `json:"maxFileBytes"`
	MaxCount     int        `json:"maxCount"`
	KeepCount    int        `json:"keepCount"`
	ProjectVersion int64    `json:"projectVersion"`
	CanSetRetention bool    `json:"canSetRetention"`
}

var artifactVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var artifactHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

const artifactColumns = `a.id,a.component_id,a.version,a.target_os,a.target_arch,a.sha256,a.filename,a.size,a.expanded_size,a.entry_count,a.created_at,(SELECT coalesce(sum(octet_length(payload)),0)=a.size FROM release_artifact_chunks WHERE artifact_id=a.id),((SELECT count(*) FROM release_units WHERE artifact_id=a.id)+(SELECT count(*) FROM release_version_items WHERE artifact_id=a.id)),a.platform_report`

func scanArtifact(row scanner) (Artifact, error) {
	var v Artifact
	var raw []byte
	err := row.Scan(&v.ID, &v.ComponentID, &v.Version, &v.TargetOS, &v.TargetArch, &v.SHA256, &v.Filename, &v.Size, &v.ExpandedSize, &v.EntryCount, &v.CreatedAt, &v.ContentAvailable, &v.ReferenceCount, &raw)
	if err == nil && raw != nil {
		err = json.Unmarshal(raw, &v.PlatformReport)
	}
	return v, err
}
func (s *Service) ArtifactWriteAccess(ctx context.Context, actor, projectID string) error {
	return s.editConfiguration(ctx, actor, projectID)
}
func (s *Service) Artifacts(ctx context.Context, actor, projectID string) (Artifacts, error) {
	out := Artifacts{Items: []Artifact{}, MaxBytes: ProjectArtifactQuota, MaxFileBytes: MaxArtifact, MaxCount: MaxArtifacts}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	out.CanSetRetention = !p.Archived && p.AccessRole == "owner"
	out.ProjectVersion = p.Version
	if err := s.db.Row(ctx, `SELECT artifact_keep_count FROM release_projects WHERE id=$1`, projectID).Scan(&out.KeepCount); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 ORDER BY a.created_at DESC,a.id`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanArtifact(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, v)
		out.UsedBytes += v.Size
	}
	return out, rows.Err()
}
func ValidateArtifactInput(in ArtifactInput, filename string) error {
	if !ValidID(in.ComponentID) || !artifactVersion.MatchString(in.Version) || !contains([]string{"linux", "windows"}, in.TargetOS) || !contains([]string{"amd64", "arm64"}, in.TargetArch) || !artifactHash.MatchString(in.SHA256) || len(filename) > 180 || !portableArchiveName(filename) || strings.Contains(filename, "/") || !strings.HasSuffix(strings.ToLower(filename), ".zip") {
		return fault.Invalid
	}
	return nil
}
func (s *Service) CreateArtifact(ctx context.Context, actor, projectID, filename string, in ArtifactInput, data []byte, info ArchiveInfo) (Artifact, error) {
	var out Artifact
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return out, err
	}
	if err := ValidateArtifactInput(in, filename); err != nil {
		return out, err
	}
	if _, err := s.component(ctx, projectID, in.ComponentID); err != nil {
		return out, err
	}
	if info.SHA256 != in.SHA256 || len(data) == 0 || len(data) > MaxArtifact {
		return out, fault.Invalid
	}
	report := BuildPlatformReport(info, in.TargetOS, in.TargetArch)
	if err := report.Validate(); err != nil {
		return out, err
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return out, err
	}
	// Global lock follows parent lock; serializes quota admission across projects.
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(919117)`); err != nil {
		return out, err
	}
	var id string
	if err := s.db.Row(ctx, `INSERT INTO release_artifacts(project_id,component_id,version,target_os,target_arch,sha256,filename,size,expanded_size,entry_count,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,clock_timestamp()) RETURNING id`, projectID, in.ComponentID, in.Version, in.TargetOS, in.TargetArch, in.SHA256, filename, len(data), info.ExpandedSize, info.EntryCount).Scan(&id); err != nil {
		return out, err
	}
	pruned, err := s.pruneArtifacts(ctx, projectID, id)
	if err != nil {
		return out, err
	}
	var used, total int64
	var count int
	if err := s.db.Row(ctx, `SELECT coalesce(sum(size) FILTER (WHERE project_id=$1),0),count(*) FILTER (WHERE project_id=$1),coalesce(sum(size),0) FROM release_artifacts`, projectID).Scan(&used, &count, &total); err != nil {
		return out, err
	}
	if used > ProjectArtifactQuota || total > GlobalArtifactQuota || count > MaxArtifacts {
		return out, fault.Conflict
	}
	for offset := 0; offset < len(data); offset += ArtifactChunk {
		if _, err := s.db.Exec(ctx, `INSERT INTO release_artifact_chunks(artifact_id,chunk_index,payload) VALUES($1,$2,$3)`, id, offset/ArtifactChunk, data[offset:min(offset+ArtifactChunk, len(data))]); err != nil {
			return out, err
		}
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_artifacts SET platform_report=$2 WHERE id=$1`, id, raw); err != nil {
		return out, err
	}
	out, err = scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.id=$1`, id))
	if err != nil {
		return out, err
	}
	out.PrunedIDs = pruned
	return out, s.touchProject(ctx, projectID)
}
func (s *Service) DeleteArtifact(ctx context.Context, actor, projectID, id string) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(id) {
		return fault.Invalid
	}
	var deleted string
	if err := s.db.Row(ctx, `DELETE FROM release_artifacts WHERE project_id=$1 AND id=$2 RETURNING id`, projectID, id).Scan(&deleted); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
func (s *Service) ArtifactData(ctx context.Context, actor, projectID, id string) (Artifact, []byte, error) {
	var out Artifact
	if _, err := s.access(ctx, actor, projectID, false); err != nil {
		return out, nil, err
	}
	if !ValidID(id) {
		return out, nil, fault.Invalid
	}
	out, err := scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 AND a.id=$2`, projectID, id))
	if err != nil {
		return out, nil, err
	}
	if !out.ContentAvailable || out.Size > MaxArtifact {
		return out, nil, fault.Conflict
	}
	rows, err := s.db.Rows(ctx, `SELECT chunk_index,payload FROM release_artifact_chunks WHERE artifact_id=$1 ORDER BY chunk_index`, id)
	if err != nil {
		return out, nil, err
	}
	defer rows.Close()
	data := make([]byte, 0, int(out.Size))
	next := 0
	for rows.Next() {
		var index int
		var chunk []byte
		if err = rows.Scan(&index, &chunk); err != nil {
			return out, nil, err
		}
		if index != next || len(data)+len(chunk) > int(out.Size) {
			return out, nil, fault.Conflict
		}
		next++
		data = append(data, chunk...)
	}
	if err = rows.Err(); err != nil {
		return out, nil, err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != out.Size || hex.EncodeToString(sum[:]) != out.SHA256 {
		return out, nil, fault.Conflict
	}
	return out, data, nil
}
