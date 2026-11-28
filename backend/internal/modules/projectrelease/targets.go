package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

// Target is an internal association. The application must reauthorize and redact
// asset metadata before constructing an API response.
type Target struct {
	ID, AssetID string
	CreatedAt   time.Time
}
type TargetState struct {
	Unit     Unit
	Archived bool
	CanEdit  bool
	Targets  []Target
}

func (s *Service) TargetState(ctx context.Context, actor, projectID, unitID string) (TargetState, error) {
	out := TargetState{Targets: []Target{}}
	if !s.db.InTransaction(ctx) || !ValidID(projectID) || !ValidID(unitID) {
		return out, fault.Invalid
	}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.Archived = p.Archived
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	out.Unit, err = scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return out, err
	}
	env, err := s.environment(ctx, projectID, out.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	out.CanEdit = environmentAllowed(p, env, actor, "configure")
	rows, err := s.db.Rows(ctx, `SELECT id,asset_id,created_at FROM release_unit_targets WHERE project_id=$1 AND unit_id=$2 ORDER BY created_at,id`, projectID, unitID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Target
		if err = rows.Scan(&v.ID, &v.AssetID, &v.CreatedAt); err != nil {
			return out, err
		}
		out.Targets = append(out.Targets, v)
	}
	return out, rows.Err()
}
func (s *Service) editUnitTargets(ctx context.Context, actor, projectID, unitID string, version int64) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(unitID) || version < 1 {
		return fault.Invalid
	}
	unit, err := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return err
	}
	if unit.Version != version {
		return fault.Conflict
	}
	return s.AuthorizeEnvironment(ctx, actor, projectID, unit.EnvironmentID, "configure")
}
func (s *Service) touchUnitTargets(ctx context.Context, projectID, unitID string) error {
	if _, err := s.db.Exec(ctx, `UPDATE release_units SET version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, unitID); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
func (s *Service) BindTarget(ctx context.Context, actor, projectID, unitID, assetID string, version int64, authorize func(context.Context, string) error) (string, error) {
	if err := s.editUnitTargets(ctx, actor, projectID, unitID, version); err != nil {
		return "", err
	}
	if !ValidID(assetID) || authorize == nil {
		return "", fault.Invalid
	}
	if err := authorize(ctx, assetID); err != nil {
		return "", err
	}
	var count int
	if err := s.db.Row(ctx, `SELECT count(*) FROM release_unit_targets WHERE unit_id=$1`, unitID).Scan(&count); err != nil {
		return "", err
	}
	if count >= 100 {
		return "", fault.Conflict
	}
	var id string
	if err := s.db.Row(ctx, `INSERT INTO release_unit_targets(project_id,unit_id,asset_id) VALUES($1,$2,$3) RETURNING id`, projectID, unitID, assetID).Scan(&id); err != nil {
		return "", err
	}
	return id, s.touchUnitTargets(ctx, projectID, unitID)
}
func (s *Service) UnbindTarget(ctx context.Context, actor, projectID, unitID, id string, version int64) error {
	if err := s.editUnitTargets(ctx, actor, projectID, unitID, version); err != nil {
		return err
	}
	if !ValidID(id) {
		return fault.Invalid
	}
	// Removing a stale association must remain possible after asset access is revoked.
	var removed string
	if err := s.db.Row(ctx, `DELETE FROM release_unit_targets WHERE project_id=$1 AND unit_id=$2 AND id=$3 RETURNING id`, projectID, unitID, id).Scan(&removed); err != nil {
		return err
	}
	return s.touchUnitTargets(ctx, projectID, unitID)
}

type TargetCheck struct {
	Code    string `json:"code"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

func BasicTargetChecks(unit Unit, protocol string, accessible, archived bool) []TargetCheck {
	checks := []TargetCheck{}
	if accessible {
		checks = append(checks, TargetCheck{"access", "passed", "资产已启用，当前授权和访问策略允许关联"})
	} else {
		checks = append(checks, TargetCheck{"access", "blocked", "资产不可访问、已停用或已删除；请重新核对授权"})
	}
	if archived {
		checks = append(checks, TargetCheck{"project", "blocked", "项目已归档"})
	} else {
		checks = append(checks, TargetCheck{"project", "passed", "项目处于使用中"})
	}
	if accessible {
		message := "当前协议不能证明具备部署通道，需接入专用执行器"
		status := "unknown"
		if unit.TargetOS == "linux" && protocol == "ssh" {
			message = "已登记 SSH 协议，连接、主机身份及执行权限尚未验证"
		}
		if protocol == "telnet" {
			status = "blocked"
			message = "Telnet 不作为项目部署通道"
		}
		checks = append(checks, TargetCheck{"transport", status, message})
	}
	checks = append(checks, TargetCheck{"platform", "unknown", "目标系统与 CPU 架构尚无可信探测证据"}, TargetCheck{"runtime", "unknown", "运行时、磁盘、目录权限和服务/IIS 依赖尚未探测"}, TargetCheck{"executor", "blocked", "部署执行器尚未开放；此报告不会连接或修改资产"})
	return checks
}
