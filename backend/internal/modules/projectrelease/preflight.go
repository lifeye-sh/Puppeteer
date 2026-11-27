package projectrelease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/secretbox"
	"time"
)

const MaxPreflightHistory = 10
const PreflightScope = "control-plane-v1"

type PreflightInput struct {
	SnapshotSHA256 string `json:"snapshotSha256"`
}
type PreflightTarget struct {
	BindingID string        `json:"bindingId"`
	AssetID   string        `json:"assetId,omitempty"`
	Checks    []TargetCheck `json:"checks"`
}
type PreflightEvidence struct {
	Version        int               `json:"version"`
	Scope          string            `json:"scope"`
	Checks         []TargetCheck     `json:"checks"`
	Targets        []PreflightTarget `json:"targets"`
	PlatformReport *PlatformReport   `json:"platformReport"`
}
type PreflightReport struct {
	ID             string            `json:"id"`
	PlanID         string            `json:"planId"`
	SnapshotSHA256 string            `json:"snapshotSha256"`
	ProjectVersion int64             `json:"projectVersion"`
	CheckedBy      string            `json:"-"`
	CheckedAt      time.Time         `json:"checkedAt"`
	ExpiresAt      time.Time         `json:"expiresAt"`
	Evidence       PreflightEvidence `json:"evidence"`
	Expired        bool              `json:"expired"`
	ContextChanged bool              `json:"contextChanged"`
	CheckedByMe    bool              `json:"checkedByMe"`
	Ready          bool              `json:"ready"`
}
type PreflightReports struct {
	Items    []PreflightReport `json:"items"`
	CanRun   bool              `json:"canRun"`
	MaxCount int               `json:"maxCount"`
}

const preflightColumns = `id,plan_id,snapshot_sha256,project_version,checked_by,checked_at,expires_at,evidence`

func scanPreflight(row scanner, actor string, projectVersion int64) (PreflightReport, error) {
	var out PreflightReport
	var raw []byte
	err := row.Scan(&out.ID, &out.PlanID, &out.SnapshotSHA256, &out.ProjectVersion, &out.CheckedBy, &out.CheckedAt, &out.ExpiresAt, &raw)
	if err != nil {
		return out, err
	}
	if err = json.Unmarshal(raw, &out.Evidence); err != nil {
		return out, err
	}
	if out.Evidence.Version != 1 || out.Evidence.Scope != PreflightScope {
		return out, fault.Conflict
	}
	out.Expired = !time.Now().Before(out.ExpiresAt)
	out.ContextChanged = out.ProjectVersion != projectVersion
	out.CheckedByMe = actor == out.CheckedBy
	return out, nil
}

// Application reauthorizes and redacts each target before serializing history.
func (s *Service) PreflightReports(ctx context.Context, actor, projectID, planID string) (PreflightReports, error) {
	out := PreflightReports{Items: []PreflightReport{}, MaxCount: MaxPreflightHistory}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	if !ValidID(planID) {
		return out, fault.Invalid
	}
	var exists string
	if err = s.db.Row(ctx, `SELECT id FROM release_plans WHERE project_id=$1 AND id=$2`, projectID, planID).Scan(&exists); err != nil {
		return out, err
	}
	out.CanRun = !p.Archived && p.AccessRole != "viewer"
	rows, err := s.db.Rows(ctx, `SELECT `+preflightColumns+` FROM release_preflight_reports WHERE project_id=$1 AND plan_id=$2 ORDER BY checked_at DESC,id LIMIT 10`, projectID, planID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		r, e := scanPreflight(rows, actor, p.Version)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, r)
	}
	return out, rows.Err()
}

// All checks are local to the control plane. The resolver must only inspect
// asset inventory, grants and access policies, never connect to the asset.
func (s *Service) RunPreflight(ctx context.Context, actor, projectID, planID string, in PreflightInput, key []byte, resolve func(context.Context, string) (string, error)) (PreflightReport, error) {
	var out PreflightReport
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return out, err
	}
	if !artifactHash.MatchString(in.SnapshotSHA256) || resolve == nil {
		return out, fault.Invalid
	}
	plan, err := s.ReleasePlan(ctx, actor, projectID, planID)
	if err != nil {
		return out, err
	}
	if plan.SnapshotSHA256 != in.SnapshotSHA256 {
		return out, fault.Conflict
	}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	evidence := PreflightEvidence{Version: 1, Scope: PreflightScope, Checks: []TargetCheck{}, Targets: []PreflightTarget{}}
	add := func(code, status, message string) {
		evidence.Checks = append(evidence.Checks, TargetCheck{Code: code, Status: status, Message: message})
	}
	add("snapshot", "passed", "固定计划快照的 SHA-256 与结构版本有效")
	if plan.ConfigurationChanged {
		add("configuration", "blocked", "当前项目配置已变化；请核对后创建新计划")
	} else {
		add("configuration", "passed", "当前组件、环境、单元、变量及目标关联与快照一致")
	}
	version, e := s.ReleaseVersion(ctx, actor, projectID, plan.ReleaseVersionID)
	if e != nil && !errors.Is(e, fault.Conflict) && !errors.Is(e, pgx.ErrNoRows) {
		return out, e
	}
	binding := false
	if e == nil && version.ManifestSHA256 == plan.Snapshot.ManifestSHA256 {
		for _, item := range version.Manifest.Items {
			if item == plan.Snapshot.Artifact {
				binding = true
				break
			}
		}
	}
	if binding {
		add("version-binding", "passed", "固定版本组合及所用制品引用一致")
	} else {
		add("version-binding", "blocked", "版本组合清单或所用制品引用不一致")
	}
	u := plan.Snapshot.Unit
	input := u.UnitInput
	process, health := runtimeModes(u.Mode)
	validRuntime := ValidateUnit(&input, plan.Snapshot.Component) == nil
	if plan.Snapshot.Runtime != nil {
		validRuntime = validRuntime && ValidateRuntime(u, plan.Snapshot.Runtime) == nil
	} else {
		validRuntime = validRuntime && !process && !health
	}
	if validRuntime {
		add("runtime-definition", "passed", "基础运行配置格式有效；实际可运行性尚未验证")
	} else {
		add("runtime-definition", "blocked", "固定的部署定义或基础运行配置无效")
	}
	if plan.Snapshot.Runtime != nil && ValidateDeployment(u, plan.Snapshot.Runtime.Deployment) == nil {
		add("deployment-definition", "passed", "发布目录及专用配置格式有效；远端资源归属、账户、证书、权限和绑定冲突仍需验证")
	} else {
		add("deployment-definition", "blocked", "计划缺少有效的发布目录或对应运行方式的专用配置；请补充配置后创建新计划")
	}
	if ValidateVariables(VariablesInput{Items: plan.Snapshot.Variables, Version: plan.Snapshot.Environment.Version}) == nil {
		add("variables", "passed", "普通变量及密钥版本引用的定义有效")
	} else {
		add("variables", "blocked", "环境变量定义无效")
	}
	secretsOK := true
	for _, variable := range plan.Snapshot.Variables {
		if variable.SecretID == "" {
			continue
		}
		var sealed []byte
		e = s.db.Row(ctx, `SELECT sealed FROM release_project_secret_versions WHERE project_id=$1 AND secret_id=$2 AND version=$3`, projectID, variable.SecretID, variable.SecretVersion).Scan(&sealed)
		if errors.Is(e, pgx.ErrNoRows) {
			secretsOK = false
			break
		}
		if e != nil {
			return out, e
		}
		plain, decryptErr := secretbox.Open(key, sealed, fmt.Sprintf("project-secret:%s:%s:%d", plan.Snapshot.ProjectID, variable.SecretID, variable.SecretVersion))
		clear(plain)
		if decryptErr != nil {
			secretsOK = false
			break
		}
	}
	if secretsOK {
		add("secret-versions", "passed", "所有固定密钥版本存在且可由当前密钥解封；未输出明文")
	} else {
		add("secret-versions", "blocked", "固定密钥版本缺失或无法解封，请检查备份及密钥配置")
	}
	a, data, e := s.ArtifactData(ctx, actor, projectID, plan.Snapshot.Artifact.ArtifactID)
	if e != nil && !errors.Is(e, fault.Conflict) && !errors.Is(e, pgx.ErrNoRows) {
		return out, e
	}
	if e != nil || manifestItem(a) != plan.Snapshot.Artifact {
		add("artifact-content", "blocked", "固定制品内容缺失、摘要不符或元数据与快照不一致")
		add("artifact-platform", "unknown", "未取得完整制品，未检查 ZIP 和原生文件头")
	} else {
		info, inspectErr := InspectArtifact(ctx, data)
		if inspectErr != nil && !errors.Is(inspectErr, fault.Invalid) {
			return out, inspectErr
		}
		if inspectErr != nil {
			add("artifact-content", "blocked", "ZIP 结构、路径、CRC 或展开限制校验失败")
			add("artifact-platform", "unknown", "ZIP 校验失败，未确认原生文件头")
		} else {
			add("artifact-content", "passed", "固定制品 SHA-256、ZIP 路径、CRC 与展开限制校验通过")
			report := BuildPlatformReport(info, u.TargetOS, u.TargetArch)
			evidence.PlatformReport = &report
			switch report.Status {
			case "conflict":
				add("artifact-platform", "blocked", "制品文件头存在明确平台冲突，请查看证据")
			case "headers-match":
				add("artifact-platform", "passed", "已识别的原生文件头未发现平台冲突；不等于运行时兼容")
			default:
				add("artifact-platform", "unknown", "无足够原生平台证据或含需复核文件；需补充兼容验证")
			}
		}
	}
	if len(plan.Snapshot.Targets) == 0 {
		add("targets", "blocked", "固定目标清单为空")
	}
	for _, target := range plan.Snapshot.Targets {
		protocol, e := resolve(ctx, target.AssetID)
		if e != nil && !errors.Is(e, fault.Denied) {
			return out, e
		}
		evidence.Targets = append(evidence.Targets, PreflightTarget{BindingID: target.BindingID, AssetID: target.AssetID, Checks: BasicTargetChecks(u, protocol, e == nil, false)})
	}
	add("deployment-spec", "unknown", "目标机上的实际资源归属、权限及健康状态需要远端核验")
	add("approval", "unknown", "创建和执行运行时按当前环境策略复查审批、快照摘要及操作人权限")
	add("executor", "unknown", "运行开始时核验在线执行器、操作范围与资源占用")
	raw, err := json.Marshal(evidence)
	if err != nil {
		return out, err
	}
	if len(raw) > 220<<10 {
		return out, fault.Invalid
	}
	var id string
	if err = s.db.Row(ctx, `INSERT INTO release_preflight_reports(plan_id,project_id,snapshot_sha256,project_version,checked_by,checked_at,expires_at,evidence) VALUES($1,$2,$3,$4,$5,clock_timestamp(),clock_timestamp()+interval '5 minutes',$6) RETURNING id`, plan.ID, projectID, plan.SnapshotSHA256, p.Version, actor, raw).Scan(&id); err != nil {
		return out, err
	}
	if _, err = s.db.Exec(ctx, `DELETE FROM release_preflight_reports WHERE plan_id=$1 AND id NOT IN (SELECT id FROM release_preflight_reports WHERE plan_id=$1 ORDER BY checked_at DESC,id LIMIT 10)`, plan.ID); err != nil {
		return out, err
	}
	return scanPreflight(s.db.Row(ctx, `SELECT `+preflightColumns+` FROM release_preflight_reports WHERE id=$1`, id), actor, p.Version)
}
