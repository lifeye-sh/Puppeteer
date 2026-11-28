# PDR-08 固定构建制品导入

日期：2026-11-19。schema 131，能力版本 110。PDR-08 状态：进行中。

## 已交付

项目配置新增“项目来源”入口。所有者创建不可变来源，固定组件、GitHub 仓库或 Jenkins 任务、端点和项目密钥版本；所有者可按版本 CAS 启停来源。维护者可导入构建，查看者只能读取配置和历史。普通上传仍独立可用。

GitHub Actions 导入固定仓库、Workflow Run ID、Artifact ID、完整提交 SHA 和 ZIP SHA-256；校验构建成功、仓库归属、非 fork 来源、制品未过期及摘要/大小。Jenkins 导入固定任务路径、数字构建编号、归档 ZIP 路径和预期 SHA-256，校验构建结束且 SUCCESS。两者在下载前后复查元数据，并进行压缩包、平台和配额校验。

成功导入在一个事务中写入制品、来源记录和审计，随即可以加入既有版本组合与发布计划。幂等键防止重复保存；同键改参数拒绝。删除未引用制品后保留来源历史，旧导入键不能再次创建该制品。

创建、下载等待及保存前都复查项目成员、当前账号、模块权限和来源启用版本。下载期间停用来源或撤权会取消读取，已下载内容不能入库。错误、审计和历史中没有令牌、认证头或临时下载链接。

## 配置与操作

GitHub 目前使用公开云 API 固定地址。凭据使用项目密钥中保存的访问令牌及固定版本；匿名读取仅在 GitHub API 自身允许时可用。来源绑定后不能换仓库、任务或密钥版本，轮换时创建新来源并停用旧来源。

Jenkins 地址由平台管理员通过服务端环境变量明确列出，空白分隔，最多 32 个。例如：

~~~text
NT_PROJECT_JENKINS_ENDPOINTS=https://ci.example.test/jenkins
~~~

公开地址使用 HTTPS。私网或回环地址必须在此清单中；HTTP 仅允许解析到私网或回环地址，不能访问公开明文端点。禁止 URL 中内嵌用户名、密码、查询串和片段；非法配置阻止启动。每次连接重新检查 DNS 并拨号到已检查 IP，不使用环境代理；Jenkins 重定向拒绝，GitHub ZIP 的一次 HTTPS 下载重定向不携带源令牌且禁止私网目的地。

使用顺序：

1. 在“项目密钥”保存 GitHub 令牌或 Jenkins 凭据。
2. 在“项目来源”绑定组件、来源位置和固定密钥版本。
3. 在构建服务完成构建，取得固定编号及可信 ZIP 摘要。
4. 点击“导入构建”，填写编号、目标平台和制品版本。
5. 在制品/版本组合中选择导入结果，再按既有审批及发布流程执行。

每项目最多 32 个来源、1000 条成功导入记录。制品继续受既有数量/容量配额约束；单个 ZIP 最大 32 MiB，来源读取总时限 90 秒。

## 接口

- `GET/POST /api/projects/{id}/sources`
- `PUT /api/projects/{id}/sources/{sourceId}`：仅启停，必须提供当前 version。
- `GET/POST /api/projects/{id}/sources/{sourceId}/imports`：固定构建导入及分页历史。

服务端不会接受导入请求中的任意 URL、命令或凭据。凭据始终通过同项目的版本化密钥外键引用，沿用已有加密和备份密钥处理。

## 验证

执行 `python scripts/project-release/verify-sources.py`，证据位于 `.local/pdr/phase1-lab/source-checks`。

已通过：GitHub HTTP 契约测试中的错仓库/fork、过期、失败构建、错构建归属、错误摘要、下载期间状态变化及私网重定向阻断；Jenkins 元数据、归档路径、失败状态、损坏制品及重定向校验；API 角色隔离、任务绑定、审计失败回滚、幂等复用、停用来源、下载期间撤销、删除制品保留来源历史。

真实 Docker Jenkins 的已完成构建经过来源 API 导入、版本组合、计划、TLS Agent 发布后，实际 `current/sample/index.html` 内容与实验制品相符。该构建的上游 GitHub 是明确标记的实验模拟服务；不将其算作真实 GitHub 云端集成验收。

协议依据为 [GitHub Artifacts API](https://docs.github.com/en/rest/actions/artifacts)、[GitHub Workflow Runs API](https://docs.github.com/en/rest/actions/workflow-runs) 和 [Jenkins Remote Access API](https://www.jenkins.io/doc/book/using/remote-access-api/)。

## 手动构建与目标平台

| 来源 | 实际构建与导入 | 目标端验收 |
| --- | --- | --- |
| GitHub.com Actions | 指定仓库 `lifeye-sh/file-manager`，不可变工作流标签、固定源码 SHA、日志、成功归档和取消独立运行 | 同一成功归档经版本、计划和 TLS Linux Agent 切换，逐一核对目标目录内 68 个文件。[真实构建与文件发布](PDR-08-github-builds.md) |
| Jenkins | 隔离官方 Jenkins 已实际提交、核实、导入并取消独立运行；样例上游使用实验固定 ZIP | 已完成构建经相同的来源 API、版本和计划进入 TLS Linux Agent，实际读取 `current/sample/index.html`。[Jenkins 构建验收](PDR-08-jenkins-builds.md) |

导入时为具体归档登记目标系统和架构，版本、计划及对应执行器核验制品。GitHub 模板运行于 Ubuntu 24.04，仓库脚本决定归档内容。Jenkins 的构建节点由已登记任务配置。两项来源到主机的实证目标都是 Linux amd64 文件发布。Windows 11 服务、IIS 和专用环境包使用各执行器独立试点记录；尚无上述外部归档直接发布至 Windows 服务或 IIS 的组合实证。GitHub 来源适用于 github.com，自托管 GitHub Enterprise 端点与自动 Webhook 未列入本轮试点。

来源导入表单必填阻断、成功反馈和历史显示，文件运行未知结果核实及排队取消、发布审批申请与禁止自审入口已通过 Playwright 浏览器交互检查。交互验收采用真实页面组件和模拟 API，后端真实执行证据由上述集成测试单独提供。
