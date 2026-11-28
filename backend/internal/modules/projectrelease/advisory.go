package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"strings"
)

// AdvisoryContext is an explicit allowlist. Never include paths, command
// arguments, user prose, target metadata, variables or secret references.
type AdvisoryContext struct {
	ProjectVersion int64  `json:"projectVersion"`
	UnitVersion    int64  `json:"unitVersion"`
	TargetOS       string `json:"targetOS"`
	TargetArch     string `json:"targetArch"`
	Mode           string `json:"mode"`
	Runtime        string `json:"runtime"`
	Kind           string `json:"applicationKind"`
	Tier           string `json:"environmentTier"`
	Requirements   string `json:"requirements"`
}

func (s *Service) AdvisoryContext(ctx context.Context, actor, unitID string) (AdvisoryContext, error) {
	var out AdvisoryContext
	if !ValidID(unitID) {
		return out, fault.Invalid
	}
	var projectID string
	if err := s.db.Row(ctx, "SELECT project_id FROM release_units WHERE id=$1", unitID).Scan(&projectID); err != nil {
		return out, err
	}
	p, err := s.Get(ctx, actor, projectID)
	if err != nil {
		return out, err
	}
	runtime, err := s.Runtime(ctx, actor, projectID, unitID)
	if err != nil {
		return out, err
	}
	if !runtime.CanEdit {
		return out, fault.Denied
	}
	c, err := s.component(ctx, projectID, runtime.Unit.ComponentID)
	if err != nil {
		return out, err
	}
	env, err := s.environment(ctx, projectID, runtime.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	requirements := []string{}
	for _, t := range runtimeTemplates(runtime.Unit, c) {
		requirements = append(requirements, t.Requirements...)
	}
	return AdvisoryContext{ProjectVersion: p.Version, UnitVersion: runtime.Unit.Version, TargetOS: runtime.Unit.TargetOS, TargetArch: runtime.Unit.TargetArch, Mode: runtime.Unit.Mode, Runtime: c.Runtime, Kind: c.Kind, Tier: env.Tier, Requirements: strings.Join(requirements, "\n")}, nil
}
