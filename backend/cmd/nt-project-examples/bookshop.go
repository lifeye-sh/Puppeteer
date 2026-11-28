//go:build linux

package main

import (
	"archive/zip"
	"bytes"
	"context"
	_ "embed"

	"errors"

	"strconv"
	"strings"

	"github.com/google/uuid"

	"puppeteer/backend/internal/modules/audit"
	r "puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/postgres"
)

//go:embed catalog.py
var apiSource string

//go:embed storefront.html
var webSource string

func fields(slug, name, description string) r.ProjectInput {
	return r.ProjectInput{Slug: slug, Name: name, Description: description}
}

func seedBookshop(ctx context.Context, db *postgres.DB, svc *r.Service, actor string, key []byte) string {
	id := take(svc.Create(ctx, actor, fields(bookshopSlug, bookshopTitle,
		"学习多组件组版。先打开「应用与版本 → 版本组合」，对比 bookshop-1.0 与 bookshop-1.1：门店首页升级，书目 API 沿用原包。再到「环境与部署 → 环境变量」，切换联调和预发布环境，查看同名密钥分别绑定 v2 和 v1。两个环境均留待关联目标资产，方便练习发起发布。"))).ID
	auditLog := audit.New(db)
	check(auditLog.Detail(ctx, actor, "project.created", uuid.NewString(), "127.0.0.1", map[string]string{"projectId": id}))
	web := take(svc.SaveComponent(ctx, actor, id, "", r.ComponentInput{ProjectInput: fields("storefront", "门店首页", "静态首页按周更新推荐书目，制品中包含可直接打开的 index.html。"), Kind: "static", Runtime: "static"}))
	api := take(svc.SaveComponent(ctx, actor, id, "", r.ComponentInput{ProjectInput: fields("catalog-api", "书目 API", "Python 3 只读接口。/catalog 返回书目，/health 提供健康检查。内部预览 /preview 使用环境绑定的令牌。"), Kind: "web", Runtime: "python"}))
	archive := func(component, version, filename, sourceName, source string) r.Artifact {
		var data bytes.Buffer
		pack := zip.NewWriter(&data)
		file := take(pack.Create(sourceName))
		_, err := file.Write([]byte(source))
		check(err)
		check(pack.Close())
		info := take(r.InspectArtifact(ctx, data.Bytes()))
		in := r.ArtifactInput{ComponentID: component, Version: version, TargetOS: "linux", TargetArch: "amd64", SHA256: info.SHA256}
		return take(svc.CreateArtifact(ctx, actor, id, filename, in, data.Bytes(), info))
	}
	firstWeb := archive(web.ID, "1.0.0", "storefront-1.0.0.zip", "index.html", strings.Replace(webSource, "FEATURED", "", 1))
	nextWeb := archive(web.ID, "1.1.0", "storefront-1.1.0.zip", "index.html", strings.Replace(webSource, "FEATURED", "<li>本周推荐 · 海边的灯塔</li>", 1))
	apiPackage := archive(api.ID, "1.0.0", "catalog-api-1.0.0.zip", "catalog.py", apiSource)
	combo := func(name, description string, front r.Artifact) {
		take(svc.CreateReleaseVersion(ctx, actor, id, r.ReleaseVersionInput{Name: name, Description: description, Items: []r.VersionArtifactInput{
			{ArtifactID: front.ID, SHA256: front.SHA256}, {ArtifactID: apiPackage.ID, SHA256: apiPackage.SHA256},
		}}))
	}
	combo("bookshop-1.0", "基线组合，门店首页与书目 API 均为 1.0.0。", firstWeb)
	combo("bookshop-1.1", "新增首页推荐位。只更新首页到 1.1.0，书目 API 继续使用已固定的 1.0.0。", nextWeb)
	generate := func(secretID string, in r.GenerateSecretInput) r.ProjectSecret {
		in.IdempotencyKey = uuid.NewString()
		in.Purpose = "internal"
		value := take(svc.GenerateSecret(ctx, actor, id, secretID, in, key))
		if value.Value != "" {
			panic("internal secret was disclosed")
		}
		action := "created"
		if secretID != "" {
			action = "rotated"
		}
		check(auditLog.Detail(ctx, actor, "project.secrets."+action, in.IdempotencyKey, "127.0.0.1", map[string]string{
			"projectId": id, "id": value.Secret.ID, "purpose": "internal", "version": strconv.FormatInt(value.Secret.Version, 10),
		}))
		return value.Secret
	}
	secret := generate("", r.GenerateSecretInput{Name: "CATALOG_PREVIEW_TOKEN"})
	generate(secret.ID, r.GenerateSecretInput{Version: 1})
	deploy := func(env r.Environment, component r.Component, art r.Artifact, name, mode string) {
		path := "/srv/bookshop/" + env.Slug + "/" + component.Slug
		unit := take(svc.SaveUnit(ctx, actor, id, "", r.UnitInput{ProjectInput: fields(component.Slug+"-"+env.Slug, env.Name+" · "+name, "练习单元，尚未绑定服务器。可在制品引用、运行配置中查看该单元的固定输入。"),
			ComponentID: component.ID, EnvironmentID: env.ID, TargetOS: "linux", TargetArch: "amd64", Mode: mode}))
		config := r.RuntimeConfig{Health: r.HealthConfig{Kind: "none"}, Deployment: &r.DeploymentConfig{Directory: path, RetainVersions: 3}}
		if mode == "systemd" {
			config.Process = &r.ProcessConfig{Executable: "/usr/bin/python3", Arguments: []string{path + "/current/catalog.py"}, WorkingDirectory: path + "/current", StartTimeoutSeconds: 30, StopTimeoutSeconds: 15}
			config.Deployment.Systemd = &r.SystemdConfig{Name: "bookshop-api-" + env.Slug, User: "bookshop", Restart: "on-failure"}
			config.Health = r.HealthConfig{Kind: "http", Port: 8086, Path: "/health", ExpectedStatus: 200, TimeoutSeconds: 3, IntervalSeconds: 5, Attempts: 5}
		}
		check(svc.SaveRuntime(ctx, actor, id, unit.ID, r.RuntimeInput{Version: unit.Version, Config: &config}, false))
		current := take(svc.UnitArtifact(ctx, actor, id, unit.ID))
		check(svc.SaveUnitArtifact(ctx, actor, id, unit.ID, r.UnitArtifactInput{Version: current.Unit.Version, ArtifactID: art.ID, SHA256: art.SHA256}, false))
	}
	for _, stage := range []struct {
		slug, name, tier, description string
		secretVersion                 int64
		front                         r.Artifact
	}{
		{"integration", "联调", "test", "首页 1.1.0 与书目 API 1.0.0 搭配联调，此环境已切换预览令牌至 v2。", 2, nextWeb},
		{"staging", "预发布", "staging", "保留 1.0 基线和令牌 v1，以便与联调环境比较。", 1, firstWeb},
	} {
		env := take(svc.SaveEnvironment(ctx, actor, id, "", r.EnvironmentInput{ProjectInput: fields(stage.slug, stage.name, stage.description), Tier: stage.tier}))
		plain := stage.slug
		check(svc.SaveVariables(ctx, actor, id, env.ID, r.VariablesInput{Version: env.Version, Items: []r.EnvironmentVariable{
			{Name: "SHOP_STAGE", Value: &plain}, {Name: "CATALOG_PREVIEW_TOKEN", SecretID: secret.ID, SecretVersion: stage.secretVersion},
		}}))
		deploy(env, web, stage.front, web.Name, "files")
		deploy(env, api, apiPackage, api.Name, "systemd")
	}
	return id
}

func verifyBookshop(ctx context.Context, svc *r.Service, actor, id string) error {
	cfg := take(svc.Configuration(ctx, actor, id))
	arts := take(svc.Artifacts(ctx, actor, id))
	versions := take(svc.ReleaseVersions(ctx, actor, id))
	secrets := take(svc.Secrets(ctx, actor, id))
	if len(cfg.Components) != 2 || len(cfg.Environments) != 2 || len(cfg.Units) != 4 || len(arts.Items) != 3 || len(versions.Items) != 2 || len(secrets.Items) != 1 {
		return errors.New("unexpected sample structure")
	}
	for _, a := range arts.Items {
		_, data, e := svc.ArtifactData(ctx, actor, id, a.ID)
		check(e)
		info := take(r.InspectArtifact(ctx, data))
		if info.SHA256 != a.SHA256 {
			return errors.New("archive hash mismatch")
		}
	}
	for _, v := range versions.Items {
		detail := take(svc.ReleaseVersion(ctx, actor, id, v.ID))
		if len(detail.Manifest.Items) != 2 {
			return errors.New("incomplete combination")
		}
	}
	for _, u := range cfg.Units {
		if u.ArtifactID == "" || !u.RuntimeConfigured {
			return errors.New("incomplete unit")
		}
	}
	refs := take(svc.SecretReferences(ctx, actor, id, secrets.Items[0].ID))
	if secrets.Items[0].Version != 2 || len(refs) != 2 || refs[0].Version == refs[1].Version {
		return errors.New("secret pins differ from fixture")
	}
	return nil
}
