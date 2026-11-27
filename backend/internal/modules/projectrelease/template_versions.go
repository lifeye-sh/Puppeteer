package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"puppeteer/backend/internal/platform/fault"
)

type TemplateVersionRef struct {
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256"`
}
type TemplateVersion struct {
	TemplateVersionRef
	Preview   RuntimeTemplatePreview `json:"preview"`
	CreatedAt time.Time              `json:"createdAt"`
}
type TemplateVersionInput struct {
	Input          RuntimeTemplateInput `json:"input"`
	ReviewedSHA256 string               `json:"reviewedSha256"`
}

func templateDigest(project, unit string, preview RuntimeTemplatePreview) (string, error) {
	preview.SHA256 = ""
	raw, err := json.Marshal(struct {
		Project, Unit string
		Preview       RuntimeTemplatePreview
	}{strings.ToLower(project), strings.ToLower(unit), preview})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(raw)
	return hex.EncodeToString(hash[:]), nil
}
func scanTemplateVersion(r scanner) (TemplateVersion, error) {
	var out TemplateVersion
	var raw []byte
	err := r.Scan(&out.Revision, &out.SHA256, &raw, &out.CreatedAt)
	if err == nil {
		err = json.Unmarshal(raw, &out.Preview)
	}
	return out, err
}
func (s *Service) TemplateVersions(ctx context.Context, actor, project, unit string) ([]TemplateVersion, error) {
	r, err := s.Runtime(ctx, actor, project, unit)
	if err != nil {
		return nil, err
	}
	if !r.CanEdit {
		return nil, fault.Denied
	}
	rows, err := s.db.Rows(ctx, `SELECT revision,sha256,preview,created_at FROM release_template_versions WHERE project_id=$1 AND unit_id=$2 ORDER BY revision DESC LIMIT 50`, project, unit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TemplateVersion{}
	for rows.Next() {
		v, e := scanTemplateVersion(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Service) PinTemplateVersion(ctx context.Context, actor, project, unit string, in TemplateVersionInput) (TemplateVersion, bool, error) {
	var out TemplateVersion
	if err := s.editUnitTargets(ctx, actor, project, unit, in.Input.UnitVersion); err != nil {
		return out, false, err
	}
	preview, err := s.PreviewRuntimeTemplate(ctx, actor, project, unit, in.Input)
	if err != nil {
		return out, false, err
	}
	if preview.SHA256 != in.ReviewedSHA256 {
		return out, false, fault.Conflict
	}
	raw, err := json.Marshal(preview)
	if err != nil {
		return out, false, err
	}
	var last, existing int
	err = s.db.Row(ctx, `SELECT coalesce(max(revision),0),coalesce(max(revision) FILTER (WHERE sha256=$3),0) FROM release_template_versions WHERE project_id=$1 AND unit_id=$2`, project, unit, preview.SHA256).Scan(&last, &existing)
	if err != nil {
		return out, false, err
	}
	if existing > 0 {
		out, err = s.templateVersion(ctx, project, unit, existing)
		return out, false, err
	}
	if last >= 50 {
		return out, false, fault.Conflict
	}
	out, err = scanTemplateVersion(s.db.Row(ctx, `INSERT INTO release_template_versions(project_id,unit_id,revision,sha256,preview,actor_id) VALUES($1,$2,$3,$4,$5,$6) RETURNING revision,sha256,preview,created_at`, project, unit, last+1, preview.SHA256, raw, actor))
	return out, err == nil, err
}
func (s *Service) templateVersion(ctx context.Context, project, unit string, revision int) (TemplateVersion, error) {
	return scanTemplateVersion(s.db.Row(ctx, `SELECT revision,sha256,preview,created_at FROM release_template_versions WHERE project_id=$1 AND unit_id=$2 AND revision=$3`, project, unit, revision))
}
func (s *Service) checkReviewedTemplate(ctx context.Context, project string, unit Unit, config *RuntimeConfig) error {
	ref := config.ReviewedTemplate
	v, err := s.templateVersion(ctx, project, unit.ID, ref.Revision)
	if err != nil {
		return err
	}
	hash, err := templateDigest(project, unit.ID, v.Preview)
	if err != nil {
		return err
	}
	plain := *config
	plain.ReviewedTemplate = nil
	if ref.SHA256 != v.SHA256 || v.SHA256 != hash || v.Preview.SHA256 != hash || !reflect.DeepEqual(v.Preview.Config, &plain) {
		return fault.Conflict
	}
	component, err := s.component(ctx, project, unit.ComponentID)
	if err != nil {
		return err
	}
	// Legacy, already-reviewed Windows drafts retain their original bytes and
	// snapshot. They still have to pass today's target compatibility checks.
	old := v.Preview.Template
	if unit.Mode == "windows-service" && unit.TargetOS == "windows" && old.ID == "windows-windows-service-"+component.Runtime && old.Revision == 1 && old.Mode == unit.Mode && old.Runtime == component.Runtime && old.TargetOS == unit.TargetOS {
		return nil
	}
	for _, template := range runtimeTemplates(unit, component) {
		if template.ID == v.Preview.Template.ID && template.Revision == v.Preview.Template.Revision {
			return nil
		}
	}
	return fault.Conflict
}
