package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxReleaseVersions = 100
const MaxReleaseVersionItems = 32
const MaxVersionBytes = 128 << 20
const MaxVersionExpandedBytes = 256 << 20

type VersionArtifactInput struct {
	ArtifactID string `json:"artifactId"`
	SHA256     string `json:"sha256"`
}
type ReleaseVersionInput struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Items       []VersionArtifactInput `json:"items"`
}

// Manifest field order and tuple sorting form the v1 digest contract. Mutable
// labels, platform reports and content availability are deliberately excluded.
type VersionManifestItem struct {
	ComponentID string `json:"componentId"`
	TargetOS    string `json:"targetOS"`
	TargetArch  string `json:"targetArch"`
	ArtifactID  string `json:"artifactId"`
	SHA256      string `json:"sha256"`
}
type VersionManifest struct {
	Version int                   `json:"version"`
	Items   []VersionManifestItem `json:"items"`
}
type ReleaseVersion struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	ManifestSHA256 string    `json:"manifestSha256"`
	ItemCount      int       `json:"itemCount"`
	ReferenceCount int       `json:"referenceCount"`
	CreatedAt      time.Time `json:"createdAt"`
}
type ReleaseVersions struct {
	Items    []ReleaseVersion `json:"items"`
	CanEdit  bool             `json:"canEdit"`
	MaxCount int              `json:"maxCount"`
	MaxItems int              `json:"maxItems"`
}
type ReleaseVersionDetail struct {
	ReleaseVersion
	Manifest  VersionManifest `json:"manifest"`
	Artifacts []Artifact      `json:"artifacts"`
	CanEdit   bool            `json:"canEdit"`
}

const releaseVersionColumns = `v.id,v.name,v.description,v.manifest_sha256,v.created_at,(SELECT count(*) FROM release_version_items WHERE version_id=v.id),(SELECT count(*) FROM release_plans WHERE release_version_id=v.id)`

func scanReleaseVersion(row scanner) (ReleaseVersion, error) {
	var v ReleaseVersion
	err := row.Scan(&v.ID, &v.Name, &v.Description, &v.ManifestSHA256, &v.CreatedAt, &v.ItemCount, &v.ReferenceCount)
	return v, err
}
func ValidateReleaseVersion(in *ReleaseVersionInput) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	if !artifactVersion.MatchString(in.Name) || utf8.RuneCountInString(in.Description) > 2000 || strings.ContainsRune(in.Description, 0) || len(in.Items) < 1 || len(in.Items) > MaxReleaseVersionItems {
		return fault.Invalid
	}
	seen := map[string]bool{}
	for i := range in.Items {
		item := &in.Items[i]
		item.ArtifactID = strings.ToLower(item.ArtifactID)
		if !ValidID(item.ArtifactID) || !artifactHash.MatchString(item.SHA256) || seen[item.ArtifactID] {
			return fault.Invalid
		}
		seen[item.ArtifactID] = true
	}
	return nil
}
func versionManifest(items []VersionManifestItem) (VersionManifest, string, error) {
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.ComponentID != b.ComponentID {
			return a.ComponentID < b.ComponentID
		}
		if a.TargetOS != b.TargetOS {
			return a.TargetOS < b.TargetOS
		}
		return a.TargetArch < b.TargetArch
	})
	m := VersionManifest{Version: 1, Items: items}
	raw, err := json.Marshal(m)
	sum := sha256.Sum256(raw)
	return m, hex.EncodeToString(sum[:]), err
}
func (s *Service) ReleaseVersions(ctx context.Context, actor, projectID string) (ReleaseVersions, error) {
	out := ReleaseVersions{Items: []ReleaseVersion{}, MaxCount: MaxReleaseVersions, MaxItems: MaxReleaseVersionItems}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	rows, err := s.db.Rows(ctx, `SELECT `+releaseVersionColumns+` FROM release_versions v WHERE v.project_id=$1 ORDER BY v.created_at DESC,v.id`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanReleaseVersion(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func (s *Service) ReleaseVersion(ctx context.Context, actor, projectID, id string) (ReleaseVersionDetail, error) {
	out := ReleaseVersionDetail{Artifacts: []Artifact{}}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	if !ValidID(id) {
		return out, fault.Invalid
	}
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	out.ReleaseVersion, err = scanReleaseVersion(s.db.Row(ctx, `SELECT `+releaseVersionColumns+` FROM release_versions v WHERE v.project_id=$1 AND v.id=$2`, projectID, id))
	if err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT `+artifactColumns+` FROM release_version_items i JOIN release_artifacts a ON a.id=i.artifact_id WHERE i.project_id=$1 AND i.version_id=$2 ORDER BY i.component_id,i.target_os,i.target_arch`, projectID, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	items := []VersionManifestItem{}
	for rows.Next() {
		a, e := scanArtifact(rows)
		if e != nil {
			return out, e
		}
		out.Artifacts = append(out.Artifacts, a)
		items = append(items, manifestItem(a))
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	var digest string
	out.Manifest, digest, err = versionManifest(items)
	if err == nil && (digest != out.ManifestSHA256 || len(items) == 0) {
		err = fault.Conflict
	}
	return out, err
}
func manifestItem(a Artifact) VersionManifestItem {
	return VersionManifestItem{ComponentID: a.ComponentID, TargetOS: a.TargetOS, TargetArch: a.TargetArch, ArtifactID: a.ID, SHA256: a.SHA256}
}

// Caller owns the transaction, including audit. The project lock serializes
// member changes, creation and artifact/version deletion across all writers.
func (s *Service) CreateReleaseVersion(ctx context.Context, actor, projectID string, in ReleaseVersionInput) (ReleaseVersionDetail, error) {
	var out ReleaseVersionDetail
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return out, err
	}
	if err := ValidateReleaseVersion(&in); err != nil {
		return out, err
	}
	var count int
	if err := s.db.Row(ctx, `SELECT count(*) FROM release_versions WHERE project_id=$1`, projectID).Scan(&count); err != nil {
		return out, err
	}
	if count >= MaxReleaseVersions {
		return out, fault.Conflict
	}
	artifacts := make([]Artifact, 0, len(in.Items))
	items := make([]VersionManifestItem, 0, len(in.Items))
	seen := map[string]bool{}
	var size, expanded int64
	for _, item := range in.Items {
		a, err := scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 AND a.id=$2`, projectID, item.ArtifactID))
		if err != nil {
			return out, err
		}
		key := a.ComponentID + "/" + a.TargetOS + "/" + a.TargetArch
		if a.SHA256 != item.SHA256 || seen[key] {
			return out, fault.Invalid
		}
		seen[key] = true
		size += a.Size
		expanded += a.ExpandedSize
		if size > MaxVersionBytes || expanded > MaxVersionExpandedBytes {
			return out, fault.Invalid
		}
		artifacts = append(artifacts, a)
		items = append(items, manifestItem(a))
	}
	// Sequential verification bounds memory. Validate all contents before insert;
	// neither a cached positive report nor matching byte counts are sufficient.
	var actualExpanded int64
	for _, a := range artifacts {
		_, data, err := s.ArtifactData(ctx, actor, projectID, a.ID)
		if err != nil {
			return out, err
		}
		info, err := InspectArtifact(ctx, data)
		if err != nil {
			return out, err
		}
		actualExpanded += info.ExpandedSize
		if actualExpanded > MaxVersionExpandedBytes {
			return out, fault.Invalid
		}
		report := BuildPlatformReport(info, a.TargetOS, a.TargetArch)
		if err = report.Validate(); err != nil {
			return out, err
		}
		raw, err := json.Marshal(report)
		if err != nil {
			return out, err
		}
		if _, err = s.db.Exec(ctx, `UPDATE release_artifacts SET platform_report=$2 WHERE id=$1`, a.ID, raw); err != nil {
			return out, err
		}
	}
	_, digest, err := versionManifest(items)
	if err != nil {
		return out, err
	}
	var id string
	if err = s.db.Row(ctx, `INSERT INTO release_versions(project_id,name,description,manifest_sha256) VALUES($1,$2,$3,$4) RETURNING id`, projectID, in.Name, in.Description, digest).Scan(&id); err != nil {
		return out, err
	}
	for _, item := range items {
		if _, err = s.db.Exec(ctx, `INSERT INTO release_version_items(version_id,project_id,component_id,target_os,target_arch,artifact_id,sha256) VALUES($1,$2,$3,$4,$5,$6,$7)`, id, projectID, item.ComponentID, item.TargetOS, item.TargetArch, item.ArtifactID, item.SHA256); err != nil {
			return out, err
		}
	}
	if err = s.touchProject(ctx, projectID); err != nil {
		return out, err
	}
	return s.ReleaseVersion(ctx, actor, projectID, id)
}
func (s *Service) DeleteReleaseVersion(ctx context.Context, actor, projectID, id string) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(id) {
		return fault.Invalid
	}
	var deleted string
	if err := s.db.Row(ctx, `DELETE FROM release_versions WHERE project_id=$1 AND id=$2 RETURNING id`, projectID, id).Scan(&deleted); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
