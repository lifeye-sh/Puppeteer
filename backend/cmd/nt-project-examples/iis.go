//go:build linux

package main

import (
	"archive/zip"
	"bytes"
	"context"

	"fmt"

	r "puppeteer/backend/internal/modules/projectrelease"
)

func iisArchive(version string) ([]byte, error) {
	var data bytes.Buffer
	zipWriter := zip.NewWriter(&data)
	headline := "城市展览中心 · 夏季展讯"
	details := "开放时间 09:00–17:00，周一闭馆。"
	if version == "1.1.0" {
		details += "周五开放夜场至 20:00，可从东门入场。"
	}
	files := []struct{ name, body string }{
		{"index.html", "<!doctype html><html lang=zh-CN><meta charset=utf-8><title>" + headline + "</title><main><h1>" + headline + "</h1><p>" + details + "</p><footer>Windows IIS 静态站点教学制品 · v" + version + "</footer></main></html>"},
		{"health.txt", "ready\n"},
		{"release.txt", "site=exhibition\nversion=" + version + "\n"},
	}
	for _, file := range files {
		dest, err := zipWriter.Create(file.name)
		if err != nil {
			return nil, err
		}
		if _, err = dest.Write([]byte(file.body)); err != nil {
			return nil, err
		}
	}
	if err := zipWriter.Close(); err != nil {
		return nil, err
	}
	return data.Bytes(), nil
}

func seedIIS(ctx context.Context, s *r.Service, actor string) (string, error) {
	p, err := s.Create(ctx, actor, meta(iisSlug, iisTitle, "阶段：发布前配置。先看「版本组合」，比较首版与夜场更新，再打开「运行配置」查看 IIS 站点、端口与健康检查。目标资产刻意留空，可在发布向导中观察前置条件。"))
	if err != nil {
		return "", fmt.Errorf("创建项目: %w", err)
	}
	c, err := s.SaveComponent(ctx, actor, p.ID, "", r.ComponentInput{ProjectInput: meta("exhibition-site", "展讯静态网站", "由 HTML 首页和 health.txt 组成，可在 IIS 托管，无需应用进程。"), Kind: "static", Runtime: "static"})
	if err != nil {
		return "", fmt.Errorf("组件: %w", err)
	}
	e, err := s.SaveEnvironment(ctx, actor, p.ID, "", r.EnvironmentInput{ProjectInput: meta("staging", "预发布", "在正式上线前检查展讯内容、站点绑定与健康页。"), Tier: "staging"})
	if err != nil {
		return "", fmt.Errorf("环境: %w", err)
	}
	u, err := s.SaveUnit(ctx, actor, p.ID, "", r.UnitInput{ProjectInput: meta("iis-preview", "预发布 · 展讯站点", "部署到 Windows x64 的 IIS 静态站点。下一步是关联获授权、配置好 IIS 的测试资产。"), ComponentID: c.ID, EnvironmentID: e.ID, TargetOS: "windows", TargetArch: "amd64", Mode: "iis-static"})
	if err != nil {
		return "", fmt.Errorf("单元: %w", err)
	}
	var latest r.Artifact
	for _, v := range []string{"1.0.0", "1.1.0"} {
		blob, err := iisArchive(v)
		if err != nil {
			return "", err
		}
		info, err := r.InspectArtifact(ctx, blob)
		if err != nil {
			return "", err
		}
		latest, err = s.CreateArtifact(ctx, actor, p.ID, "exhibition-site-"+v+".zip", r.ArtifactInput{ComponentID: c.ID, Version: v, TargetOS: "windows", TargetArch: "amd64", SHA256: info.SHA256}, blob, info)
		if err != nil {
			return "", fmt.Errorf("制品: %w", err)
		}
		desc := "首版展讯，包含开放时间、健康页及版本文件。"
		if v == "1.1.0" {
			desc = "增加周五夜场与入场说明，预发布单元已引用此版本的制品。"
		}
		_, err = s.CreateReleaseVersion(ctx, actor, p.ID, r.ReleaseVersionInput{Name: "exhibition-" + v, Description: desc, Items: []r.VersionArtifactInput{{ArtifactID: latest.ID, SHA256: info.SHA256}}})
		if err != nil {
			return "", fmt.Errorf("版本: %w", err)
		}
	}
	if err = s.SaveUnitArtifact(ctx, actor, p.ID, u.ID, r.UnitArtifactInput{ArtifactID: latest.ID, SHA256: latest.SHA256, Version: u.Version}, false); err != nil {
		return "", fmt.Errorf("引用: %w", err)
	}
	state, err := s.UnitArtifact(ctx, actor, p.ID, u.ID)
	if err != nil {
		return "", err
	}
	config := r.RuntimeConfig{
		Deployment: &r.DeploymentConfig{Directory: `C:\Sites\ExhibitionPreview`, RetainVersions: 3, IIS: &r.IISConfig{SiteName: "exhibition-preview", ApplicationPool: "exhibition-preview", ManagedRuntimeVersion: "none", PipelineMode: "Integrated", Bindings: []r.IISBinding{{Protocol: "http", IPAddress: "127.0.0.1", Port: 8088, Hostname: "exhibition.example.test"}}}},
		Health:     r.HealthConfig{Kind: "http", Port: 8088, Path: "/health.txt", ExpectedStatus: 200, Attempts: 5, TimeoutSeconds: 2, IntervalSeconds: 3},
	}
	if err = s.SaveRuntime(ctx, actor, p.ID, u.ID, r.RuntimeInput{Config: &config, Version: state.Unit.Version}, false); err != nil {
		return "", fmt.Errorf("运行配置: %w", err)
	}
	return p.ID, nil
}
