# GitHub 固定提交构建

来源创建页可为 GitHub 仓库绑定构建工作流、不可变发布标签和固定凭据版本。保持标签字段为空即可继续使用已有制品导入流程。手动构建需要对该仓库有 Actions 写权限和 Contents 读权限的令牌。

## 仓库准备

1. 将页面提供的 [工作流模板](../../../backend/internal/platform/projectsource/nt-release.yml) 保存到默认分支的 `.github/workflows/nt-release.yml`，在 GitHub 发布包含该文件的不可变 Release。来源中填写其标签。标签和分支名称需要唯一。
2. 在要构建的源码提交中提供 `.next-terminal/build.sh`，用锁定的项目依赖构建并将产物写入 `dist/`。可选择与工作流不同的源码提交。
3. 在项目来源的「构建」中输入完整小写 40 位提交 SHA，确认后提交。模板使用 GitHub 托管的 Ubuntu 24.04 运行器，先按固定 SHA 签出并复验 HEAD，再运行项目脚本。工作流除只读仓库权限外不请求其他权限，不持久化 checkout 凭据，运行上限为 30 分钟。

控制面读取不可变发布标签对应的 Git 对象，核对固定版本的工作流正文及源码提交。提交前保存源码和工作流两份摘要及审计。GitHub 分配的运行 ID、请求绑定标题、仓库和源仓库身份、工作流路径、工作流版本和首次运行尝试共同用于状态核实。响应丢失后系统按工作流、时间、事件和提交查找唯一对应记录。查找超过单页证据窗口或无法核对时保留未知状态。

构建页支持核实、取消、读取限量纯文本日志和导入。导入时选取 GitHub 上传动作提供的 Artifact ID 与归档 SHA-256，后端校验当前可访问的成功构建、源码提交、工作流 SHA、运行 ID、Artifact ID 和摘要，再走既有 ZIP 与制品库校验。下载签名 URL 使用独立无凭据连接。重跑同一 GitHub Run 产生新的 attempt 时须单独处理。

## 验证

平台连接器测试覆盖固定输入、标签冲突、篡改模板、回执丢失查找、错误工作流提交、运行尝试变化、取消和制品归属。PostgreSQL 集成测试覆盖旧 Jenkins 构建、固定来源创建、幂等键与 SHA 冲突，以及本地构建与导入的归属检查。

[GitHub 工作流 REST 接口](https://docs.github.com/en/rest/actions/workflows?apiVersion=2026-03-10) · [不可变发布标签](https://docs.github.com/en/code-security/concepts/supply-chain-security/immutable-releases)

2026-11-24 在隔离实验环境重新运行 `python scripts/project-release/verify-builds.py`。真实 Jenkins 的 `pdr-sample` 第 5 次构建成功导入，`pdr-cancellable` 第 2 次构建取消后核实终态。脚本同时通过 GitHub 固定提交连接器、明确拒绝与结果未知的区分、PostgreSQL 来源归属和 `go vet`。

同日通过发布中心 HTTP API 对指定 GitHub 仓库 `lifeye-sh/file-manager` 完成真实验收。`master` 提交 `da2746d37519d1c90fc716658902760798fad67d` 添加受管工作流和项目构建脚本，本机运行同一脚本通过 46 项测试。专用标签 `nt-pdr-phase1-acceptance-20261124` 固定该工作流。创建预发布 456371124 后立即恢复并读回仓库级不可变发布开关为关闭，再次读取该预发布仍为 `immutable=true`。[仓库提交](https://github.com/lifeye-sh/file-manager/commit/da2746d37519d1c90fc716658902760798fad67d) · [专用预发布](https://github.com/lifeye-sh/file-manager/releases/tag/nt-pdr-phase1-acceptance-20261124)

| 产品操作 | 实测结果 |
| --- | --- |
| 按指定 SHA 构建、重复提交、查看日志 | 发布中心记录请求 `2b045a31-492e-47ec-8111-783fa8d72d1f`。相同幂等键复用原记录；GitHub 首次运行完成，发布中心核实成功并读取已脱敏的构建日志。[成功运行 45339232359](https://github.com/lifeye-sh/file-manager/actions/runs/45339232359) |
| 选择制品、验证、入库、重复导入 | `release` 归档编号 `14894887289`，217830 字节，SHA-256 为 `654a6e73464a32227a8a547b9f800f9e8e861f6863fec0c277ad1a991fbe7c04`。经签名下载、归属、摘要和 ZIP 校验写入制品库，重复导入复用 PostgreSQL 记录 `d26d7c57-fc10-4ad7-9c61-b01832849622`。上游配置保留 7 天。[构建归档](https://github.com/lifeye-sh/file-manager/actions/runs/45339232359/artifacts/14894887289) |
| 发起并核实取消 | 独立请求 `e050963a-bfd6-4583-9812-2d239d15c057` 经发布中心取消，GitHub 与发布中心均读回 `cancelled`。[取消运行 45339285693](https://github.com/lifeye-sh/file-manager/actions/runs/45339285693) |

该应用归档包含 Node.js 源码、前端资源和依赖锁文件。运行环境需安装与目标平台兼容的生产依赖。真实验收使用内存 PostgreSQL、每次生成的制品库凭据加密密钥和标准输入传入的 GitHub 令牌；结束后已移除测试库。重新验收时，给 `TestProjectGitHubBuildEndToEnd` 提供专用临时 PostgreSQL 的 `NT_TEST_DATABASE_URL`、授权仓库 `NT_PDR_GITHUB_LIVE_REPO`、标签 `NT_PDR_GITHUB_LIVE_TAG` 及源码 `NT_PDR_GITHUB_LIVE_SHA`。该用例实际提交并取消构建。[真实验收用例](../../../backend/internal/application/project_builds_github_live_test.go)

### 已成功的 GitHub 制品经 TLS Agent 切换文件

2026-11-24，`TestProjectGitHubPublishedFiles` 使用原运行 `45339232359` 的同一归档，耗时 84.62 秒。原测试数据库早已清理，新测试库只恢复了本地待核实的请求标识和上游编号。发布中心在线核实 GitHub 成功状态，并通过与普通用户相同的 API 完成导入、单位绑定、固版、生成计划和执行。Linux Agent 通过 TLS 接入发布中心，实际切换 `current`。测试从产品 API 下载库内 ZIP，将归档中的 68 个文件与切换后的文件逐一比对，解包共 750657 字节，全部内容一致。[验收用例](../../../backend/internal/application/project_github_published_files_linux_test.go)

| 记录 | 值 |
| --- | --- |
| 固定上游归档 | `14894887289`，SHA-256 `654a6e73464a32227a8a547b9f800f9e8e861f6863fec0c277ad1a991fbe7c04` |
| 导入 / 版本 | `0c70ae8c-5f07-470c-bc6a-64ac468ecc39` / `54cf7d22-741f-4175-944a-6d729fb18679` |
| 发布计划 / 文件运行 | `eebf58a0-f1d8-463b-9039-9d619b19c72e` / `d424e1af-ef52-44dc-808a-9851d0fc37ad` |

本轮复用既有运行。临时容器的 DNS 无法解析 GitHub 返回的 Azure Blob 域名，验收时用宿主机 DNS 解析该域名，将公共 IPv4 地址映射给当次容器；下载继续验证原始域名的 TLS 证书、归档归属及固定摘要。测试结束后已移除临时 PostgreSQL 和网络。
