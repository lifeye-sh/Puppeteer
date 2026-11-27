//go:build linux

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"

	"puppeteer/backend/internal/modules/authorization"
	"puppeteer/backend/internal/modules/identity"
	rel "puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/modules/resource"
	"puppeteer/backend/internal/platform/postgres"
	"puppeteer/backend/internal/platform/projectfilejob"
	"puppeteer/backend/internal/platform/projectrunner"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func take[T any](v T, err error) T { check(err); return v }
func meta(slug, name, description string) rel.ProjectInput {
	return rel.ProjectInput{Slug: slug, Name: name, Description: description}
}

type fixture struct {
	ctx                       context.Context
	db                        *postgres.DB
	svc                       *rel.Service
	owner, project, requester string
}

func (f fixture) exec(q string, args ...any) { _, err := f.db.Exec(f.ctx, q, args...); check(err) }
func (f fixture) id(q string, args ...any) string {
	var id string
	check(f.db.Row(f.ctx, q, args...).Scan(&id))
	return id
}
func (f fixture) allowed(ctx context.Context, actor, asset string) error {
	subject, err := identity.LoadSubject(ctx, f.db, actor)
	if err != nil {
		return err
	}
	auth := authorization.New(f.db)
	actions, err := auth.Actions(ctx, actor, subject.User.Type)
	if err != nil {
		return err
	}
	if !subject.Enabled || !slices.Contains(actions, "project.manage") {
		return fmt.Errorf("missing project permission")
	}
	resources := resource.New(f.db)
	filter := resource.Filter{ID: asset, EnabledOnly: true, All: subject.User.Type == "admin", Limit: 1}
	if !filter.All {
		filter.Targets, err = auth.Targets(ctx, actor, subject.DepartmentIDs)
		if err != nil {
			return err
		}
	}
	list, _, err := resources.List(ctx, filter)
	if err != nil {
		return err
	}
	if len(list) != 1 {
		return fmt.Errorf("target outside allowed scope")
	}
	scope, err := resources.Scope(ctx, asset)
	if err != nil {
		return err
	}
	forced, err := auth.ForcedPolicies(ctx, actor, subject.DepartmentIDs, scope)
	if err != nil {
		return err
	}
	d, err := auth.Evaluate(ctx, authorization.Facts{UserID: actor, DepartmentIDs: subject.DepartmentIDs, ResourceIDs: scope, ForcedIDs: forced, IP: "127.0.0.1", Action: "connect"})
	if err == nil && !d.Allowed {
		return fmt.Errorf("target denied by policy")
	}
	return err
}

func (f fixture) rehearsal(plan rel.ReleasePlanDetail, data []byte, artifact rel.Artifact, asset string) string {
	// Rehearse a real ZIP activation inside a fresh local scratch directory. The database
	// stores the resulting execution journal, with an already-revoked historical runner.
	dir := take(os.MkdirTemp("", "nt-release-example-"))
	defer os.RemoveAll(dir)
	root := take(os.OpenRoot(dir))
	defer root.Close()
	reg := f.id("INSERT INTO agent_registration_tokens(token_hash,name,network_scope,created_by,consumed_at,revoked_at) VALUES($1,$2,'[]',$3,now(),now()) RETURNING id", uuid.NewString(), "样例临时执行器（已结束）", f.owner)
	runner := f.id("INSERT INTO agent_gateway_configs(registration_id,name,credential_hash,os,arch,version,network_scope,revoked_at) VALUES($1,$2,$3,'linux','amd64','teaching-local','[]',now()) RETURNING id", reg, "样例临时执行器（已结束）", uuid.NewString())
	owner := projectfilejob.Owner{ProjectID: f.project, UnitID: plan.UnitID, TargetID: asset, RunnerID: runner}
	take(projectfilejob.Init(f.ctx, root, owner))
	// The store binds issuedAt and deadline exactly to PostgreSQL microsecond timestamps.
	now := time.Now().UTC().Truncate(time.Microsecond)
	b := projectrunner.Binding{Protocol: projectrunner.FileProtocol, RequestID: uuid.NewString(), ProjectID: f.project, PlanID: plan.ID, PlanSHA256: plan.SnapshotSHA256, RunID: uuid.NewString(), TargetID: asset, StepID: uuid.NewString(), ActorID: f.owner, RunnerID: runner, LeaseEpoch: 1}
	req := projectrunner.FileRequest{Binding: b, UnitID: plan.UnitID, Operation: projectrunner.ApplyFiles, Platform: projectrunner.Platform{OS: "linux", Architecture: "amd64"}, ArtifactSHA256: artifact.SHA256, ArtifactSize: int64(len(data)), RetainVersions: 3, IssuedAt: now, Deadline: now.Add(3 * time.Minute)}
	digest := take(req.Digest())
	grant := projectrunner.FileGrant{Binding: b, UnitID: plan.UnitID, RequestSHA256: digest, Platform: req.Platform, ExpiresAt: req.Deadline}
	record := take(projectfilejob.Execute(f.ctx, root, owner, req, grant, data))
	receipt := take(record.ResultReceipt())
	check(receipt.Validate(req))
	if receipt.State != projectrunner.Succeeded || receipt.Revision != 1 {
		panic("teaching rehearsal did not complete")
	}
	f.exec("INSERT INTO release_file_instances(project_id,unit_id,asset_id,runner_id,revision,lease_epoch) VALUES($1,$2,$3,$4,1,1)", f.project, plan.UnitID, asset, runner)
	f.exec("INSERT INTO release_file_runs(id,project_id,unit_id,asset_id,plan_id,actor_id,idempotency_key,snapshot_sha256,request_id,step_id,state,claim_token,request,request_sha256,receipt,created_at,started_at,deadline,ended_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'succeeded',$11,$12,$13,$14,$15,$16,$17,$18)", b.RunID, f.project, plan.UnitID, asset, plan.ID, f.owner, uuid.NewString(), plan.SnapshotSHA256, b.RequestID, b.StepID, uuid.NewString(), take(json.Marshal(req)), digest, take(json.Marshal(receipt)), now, req.IssuedAt, req.Deadline, receipt.FinishedAt)
	f.exec("INSERT INTO release_file_events(run_id,from_state,to_state,reason,created_at) VALUES($1,'','queued','',$2),($1,'queued','running','',$3),($1,'running','succeeded','',$4)", b.RunID, now, receipt.StartedAt, receipt.FinishedAt)
	return b.RunID
}

func (f fixture) createReview() string {
	project := take(f.svc.Create(f.ctx, f.owner, meta(reviewSlug, reviewTitle, "测试环境已用隔离目录核验 2.1.0 并生成生产晋级计划，当前等待双人审批。先在「概览 → 待我审批」核对版本和目标，再到「发布记录」查看测试回执。两个目标均为演示资产。")))
	f.project = project.ID
	f.requester = f.id("INSERT INTO users(username,nickname,password_hash,type,status,remark) VALUES('sample-release-applicant','样例发布申请人','!','user','enabled','仅用于生产晋级教学。无可用登录密码，登录已锁定。') RETURNING id")
	f.exec("INSERT INTO login_locks(username,failures,locked_until) VALUES('sample-release-applicant',1,'2100-01-01T00:00:00Z')")
	role := f.id("INSERT INTO roles(name) VALUES('样例 · 生产晋级申请（仅项目功能）') RETURNING id")
	f.exec("INSERT INTO role_permissions(role_id,action) VALUES($1,'project.manage')", role)
	f.exec("INSERT INTO user_roles(user_id,role_id) VALUES($1,$2)", f.requester, role)
	check(f.svc.ChangeMember(f.ctx, f.owner, f.project, f.requester, "maintainer", project.Version, true))
	c := take(f.svc.SaveComponent(f.ctx, f.owner, f.project, "", rel.ComponentInput{ProjectInput: meta("customer-portal", "客户门户", "一个静态站点，测试和生产共同使用同一份已固定的 ZIP。"), Kind: "static", Runtime: "static"}))
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	w := take(archive.Create("index.html"))
	_, err := w.Write([]byte("<!doctype html><html lang='zh-CN'><meta charset='utf-8'><title>客户门户</title><h1>客户门户 2.1.0</h1><p>本包用于演示先测试、再晋级和审批的流程。</p></html>"))
	check(err)
	check(archive.Close())
	data := buf.Bytes()
	info := take(rel.InspectArtifact(f.ctx, data))
	a := take(f.svc.CreateArtifact(f.ctx, f.owner, f.project, "customer-portal-2.1.0.zip", rel.ArtifactInput{ComponentID: c.ID, Version: "2.1.0", TargetOS: "linux", TargetArch: "amd64", SHA256: info.SHA256}, data, info))
	v := take(f.svc.CreateReleaseVersion(f.ctx, f.owner, f.project, rel.ReleaseVersionInput{Name: "portal-2.1.0", Description: "已固定的客户门户版本。两个环境共享相同的制品摘要。", Items: []rel.VersionArtifactInput{{ArtifactID: a.ID, SHA256: a.SHA256}}}))
	cred := f.id("INSERT INTO credentials(name,kind,username) VALUES('样例 · 门户演示占位（未配置密码）','password','example') RETURNING id")
	var source string
	for _, e := range []struct{ tier, env, unit, host string }{{"test", "集成测试", "测试站点", "qa.portal.example.invalid"}, {"production", "生产环境", "生产站点", "production.portal.example.invalid"}} {
		env := take(f.svc.SaveEnvironment(f.ctx, f.owner, f.project, "", rel.EnvironmentInput{ProjectInput: meta(e.tier, e.env, "客户门户的"+e.env+"。"), Tier: e.tier}))
		if e.tier == "production" {
			check(f.svc.SaveEnvironmentPolicy(f.ctx, f.owner, f.project, env.ID, rel.EnvironmentPolicyInput{Version: env.Version, Policy: &rel.EnvironmentPolicy{Configure: []string{}, Deploy: []string{f.requester}, Approve: []string{}, Operate: []string{}, RequireApproval: true}}))
			env.Version++
		}
		unit := take(f.svc.SaveUnit(f.ctx, f.owner, f.project, "", rel.UnitInput{ProjectInput: meta("portal-"+e.tier, e.unit, "Linux 文件分发 · 本地教学目标"), ComponentID: c.ID, EnvironmentID: env.ID, TargetOS: "linux", TargetArch: "amd64", Mode: "files"}))
		check(f.svc.SaveRuntime(f.ctx, f.owner, f.project, unit.ID, rel.RuntimeInput{Version: unit.Version, Config: &rel.RuntimeConfig{Health: rel.HealthConfig{Kind: "none"}, Deployment: &rel.DeploymentConfig{Directory: "/srv/demo-portal/" + e.tier, RetainVersions: 3}}}, false))
		check(f.svc.SaveUnitArtifact(f.ctx, f.owner, f.project, unit.ID, rel.UnitArtifactInput{Version: unit.Version + 1, ArtifactID: a.ID, SHA256: a.SHA256}, false))
		asset := f.id("INSERT INTO resource_registry(kind,display_name) VALUES('asset',$1) RETURNING id", "样例 · 门户"+e.unit)
		f.exec("INSERT INTO assets(id,protocol,host,port,credential_id,description) VALUES($1,'ssh',$2,22,$3,'晋级教学专用的占位资产，未连接远端主机。')", asset, e.host, cred)
		if e.tier == "production" {
			f.exec("INSERT INTO grants(user_id,resource_id) VALUES($1,$2)", f.requester, asset)
		}
		ownerAllowed := func(ctx context.Context, id string) error { return f.allowed(ctx, f.owner, id) }
		take(f.svc.BindTarget(f.ctx, f.owner, f.project, unit.ID, asset, unit.Version+2, ownerAllowed))
		plan := take(f.svc.CreateReleasePlan(f.ctx, f.owner, f.project, rel.ReleasePlanInput{PromotionSourcePlanID: source, Name: "portal-" + e.tier + "-2.1.0", UnitID: unit.ID, ReleaseVersionID: v.ID, ManifestSHA256: v.ManifestSHA256, UnitVersion: unit.Version + 3, ComponentVersion: c.Version, EnvironmentVersion: env.Version}, ownerAllowed))
		if e.tier == "test" {
			f.rehearsal(plan, data, a, asset)
			source = plan.ID
			continue
		}
		take(f.svc.RequestPlanReview(f.ctx, f.requester, f.project, plan.ID, rel.ReviewInput{IdempotencyKey: uuid.NewString(), SnapshotSHA256: plan.SnapshotSHA256, Reason: "请复核门户 2.1.0 生产晋级。测试单元已用本地临时目录核验了相同制品，本次仅申请生产审批，生产目标尚未执行。"}, f.allowed))
		listed := take(f.svc.PlanReviews(f.ctx, f.owner, f.project, plan.ID))
		if len(listed.Items) != 1 || !listed.Items[0].CanDecide || !listed.RequireApproval {
			panic("pending review is not actionable")
		}
	}
	return f.project
}
