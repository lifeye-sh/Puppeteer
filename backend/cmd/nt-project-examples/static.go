//go:build linux

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"

	"github.com/google/uuid"
	rel "puppeteer/backend/internal/modules/projectrelease"
)

func helpArchive() []byte {
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for _, file := range []struct{ name, text string }{
		{"index.html", "<!doctype html><html lang='zh-CN'><meta charset='utf-8'><title>帮助中心</title><link rel='stylesheet' href='site.css'><main><h1>帮助中心</h1><p>站点版本 1.2.0</p><p>本制品演示 ZIP 上传、固定版本、文件激活和批次验收。</p></main></html>"},
		{"site.css", "body{font:18px/1.6 system-ui;color:#223045}main{max-width:44rem;margin:5rem auto}"},
	} {
		entry := take(writer.Create(file.name))
		_, err := entry.Write([]byte(file.text))
		check(err)
	}
	check(writer.Close())
	return body.Bytes()
}

func (f fixture) createStatic() string {
	ctx, svc, actor := f.ctx, f.svc, f.owner
	p := take(svc.Create(ctx, actor, meta(staticSlug, staticTitle, "查看帮助中心 ZIP 和 site-1.2.0 版本组合。从发布记录查看临时目录的文件激活回执，在分批发布中核对批次验收。演示目标已下线。")))
	f.project = p.ID
	c := take(svc.SaveComponent(ctx, actor, p.ID, "", rel.ComponentInput{ProjectInput: meta("docs-site", "帮助中心网站", "将 index.html 和样式文件打成一个 ZIP。"), Kind: "static", Runtime: "static"}))
	e := take(svc.SaveEnvironment(ctx, actor, p.ID, "", rel.EnvironmentInput{ProjectInput: meta("staging", "预发布环境", "单目标验收静态文件。"), Tier: "staging"}))
	u := take(svc.SaveUnit(ctx, actor, p.ID, "", rel.UnitInput{ProjectInput: meta("docs-staging", "帮助中心 · 文件分发", "激活后保留三个版本。"), ComponentID: c.ID, EnvironmentID: e.ID, TargetOS: "linux", TargetArch: "amd64", Mode: "files"}))
	check(svc.SaveRuntime(ctx, actor, p.ID, u.ID, rel.RuntimeInput{Version: u.Version, Config: &rel.RuntimeConfig{Health: rel.HealthConfig{Kind: "none"}, Deployment: &rel.DeploymentConfig{Directory: "/srv/demo-help-site", RetainVersions: 3}}}, false))
	data := helpArchive()
	info := take(rel.InspectArtifact(ctx, data))
	a := take(svc.CreateArtifact(ctx, actor, p.ID, "help-1.2.0.zip", rel.ArtifactInput{ComponentID: c.ID, Version: "1.2.0", TargetOS: "linux", TargetArch: "amd64", SHA256: info.SHA256}, data, info))
	check(svc.SaveUnitArtifact(ctx, actor, p.ID, u.ID, rel.UnitArtifactInput{Version: u.Version + 1, ArtifactID: a.ID, SHA256: a.SHA256}, false))
	credential := f.id("INSERT INTO credentials(name,kind,username) VALUES('样例 · 帮助中心归档目标','password','retired-fixture') RETURNING id")
	asset := f.id("INSERT INTO resource_registry(kind,display_name) VALUES('asset','样例 · 静态站点临时 Linux 目标') RETURNING id")
	f.exec("INSERT INTO assets(id,protocol,host,port,credential_id,description) VALUES($1,'ssh','192.0.2.10',22,$2,'仅用于复盘，执行器已下线。')", asset, credential)
	allowed := func(c context.Context, id string) error { return f.allowed(c, actor, id) }
	take(svc.BindTarget(ctx, actor, p.ID, u.ID, asset, u.Version+2, allowed))
	v := take(svc.CreateReleaseVersion(ctx, actor, p.ID, rel.ReleaseVersionInput{Name: "site-1.2.0", Description: "固定帮助中心制品和摘要。", Items: []rel.VersionArtifactInput{{ArtifactID: a.ID, SHA256: a.SHA256}}}))
	plan := take(svc.CreateReleasePlan(ctx, actor, p.ID, rel.ReleasePlanInput{Name: "docs-staging-1.2.0", UnitID: u.ID, ReleaseVersionID: v.ID, ManifestSHA256: v.ManifestSHA256, UnitVersion: u.Version + 3, ComponentVersion: c.Version, EnvironmentVersion: e.Version}, allowed))
	rollout := take(svc.CreateRollout(ctx, actor, p.ID, rel.RolloutInput{Name: "帮助中心预发布验收", IdempotencyKey: uuid.NewString(), Steps: []rel.RolloutStep{{PlanID: plan.ID}}, BatchSize: 1, TrafficMode: "downtime"}, allowed))
	empty := 0
	opened := take(svc.ChangeRollout(ctx, actor, p.ID, rollout.ID, "open", rel.RolloutAction{Version: rollout.Version, Healthy: &empty}, allowed))
	run := f.rehearsal(plan, data, a, asset)
	// Attach the completed local installation to its exact asset and fixed plan.
	f.exec("UPDATE release_rollout_targets SET run_id=$1 WHERE rollout_id=$2 AND asset_id=$3 AND plan_id=$4 AND reserved", run, rollout.ID, asset, plan.ID)
	finished := take(svc.ChangeRollout(ctx, actor, p.ID, rollout.ID, "advance", rel.RolloutAction{Version: opened.Version, Serving: true, Healthy: &empty}, allowed))
	if finished.State != "succeeded" || len(finished.Targets) != 1 || !finished.Targets[0].Verified {
		panic(errors.New("local installation did not pass batch verification"))
	}
	f.exec("UPDATE resource_registry SET enabled=false WHERE id=$1", asset)
	f.exec("UPDATE credentials SET deleted_at=now() WHERE id=$1", credential)
	return p.ID
}
