# PDR-12 上游作业晋级实测

2026-11-24 22:58（北京时间），GitHub Actions 和 Jenkins 在隔离候选环境完成固定制品晋级。Linux Agent 已将同一份构建归档发布到测试环境。两个上游分别向自己的生产单元申请草案，首次投递与重试均有服务端记录。[发布计划 Webhook](PDR-12-plan-webhooks.md)

## 构建与源发布

| 项目 | 本次验收值 |
|---|---|
| GitHub 仓库与工作流 | `lifeye-sh/file-manager`，`.github/workflows/nt-release.yml`，工作流 ID `428673344` |
| 不可变发布标签 | `nt-pdr-phase1-acceptance-20261124` |
| 提交 | `da2746d37519d1c90fc716658902760798fad67d` |
| 成功构建 | [GitHub Actions 45418040874](https://github.com/lifeye-sh/file-manager/actions/runs/45418040874)，首次运行 |
| 归档 | `release`，ID `14933845229`，217830 字节 |
| 归档 SHA-256 | `a47c5449e7888ec15dfd097380cf46bb5b05839b21da7c9c58b67d7576fe5acd` |
| 源计划 | `8f178816-8673-4130-8382-0055a7c5af4e` |
| 测试环境成功运行 | `bcd0503b-e37a-4c7e-ae18-e60d1e47af3b` |
| 两份草案固定的发布版本 | `e0cf2c56-8514-4f7e-b37a-555735f36100` |

本地中继通过 GitHub API 核对工作流、提交、成功状态和归档摘要，再向内网控制面作签名投递。Jenkins 的 `pdr12-verified-promotion` 作业第 1 次构建直接通过 HTTPS 投递，构建结果为 `SUCCESS`，两次请求均返回 HTTP 200。两个发送方使用独立的 Webhook 和签名密钥。已取消的 GitHub 运行在成功状态检查处被拒绝。[GitHub 中继](../../../scripts/project-release/verify-github-promotion.py) · [Jenkins 作业](../../../backend/fixtures/project-release/jenkins-promotion.groovy) · [已取消的运行](https://github.com/lifeye-sh/file-manager/actions/runs/45339285693)

## 草案、去重与生产审批

| 来源 | 生产草案 | 首次创建 / 重试返回原草案 | 投递回执 / 成功审计 | 审批记录 / 生产执行 |
|---|---|---:|---:|---:|
| GitHub Actions 经本地中继 | `48c6e390-20b5-43ec-9b4b-c37524ebd46b` | 1 / 1 | 1 / 1 | 0 / 0 |
| Jenkins 作业直接投递 | `67e98e2f-4453-4c73-b411-1ebec59c4438` | 1 / 1 | 1 / 1 | 0 / 0 |

服务端逐份核对了生产单元、源运行、发布版本、制品摘要和草案状态。重试沿用各自的事件 UUID，两次返回相同的草案 ID。生产策略要求独立审批。[控制面集成测试](../../../backend/internal/application/project_live_publishers_linux_test.go)

## 复验

从仓库根目录在 PowerShell 运行下列命令。需要 Git 凭据管理器中可用于该测试仓库的凭据、Python、PowerShell 7、Docker，以及脚本列出的固定镜像和 Go 依赖缓存。每次复验使用新的证据目录。新的请求 UUID 将发起一次测试构建。

```powershell
$requestId = [guid]::NewGuid().ToString()
python scripts/project-release/verify-upstream-promotions.py --request-id $requestId --output ".local/pdr/phase2-upstream/$requestId"
```

已有构建归档和 `provenance.json` 时，可改用 `--input <归档目录>` 复验同一构建。运行器建立临时数据库、Linux Agent 和 Jenkins 环境，完成后清理。此次运行的证据位于 `.local/pdr/phase2-upstream/acceptance-01/`。`verification.json` 汇总双方投递，`github.json` 和 `jenkins.json` 保存发送方回执，`fixture/result.json` 保存服务端核对结果。[统一验收入口](../../../scripts/project-release/verify-upstream-promotions.py)
