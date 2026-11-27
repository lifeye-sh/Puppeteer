# PDR-09 运行配置模板与 AI 准备草稿

## Linux 应用模板与真实 systemd

2026-11-24，使用独立 Debian 13.7 amd64 容器，PID 1 为 systemd 257.13。两次测试从已登录用户的模板预览开始，创建已审查方案，保存运行配置、上传 ZIP、固版、申请单元租约并核实目标。TLS Agent 使用非 root 账号 `nobody`、固定组 `nogroup` 运行真实应用。控制面读回发布成功和修订 1，独立客户端再次访问环回 `/health` 并核对 HTTP 200 与应用正文。

| 模板 | 制品和运行时 | 首发运行 ID | 耗时 |
| --- | --- | --- | --- |
| Linux systemd / Node.js | 固定 Node.js 20.20.2，ZIP 内 `server.cjs` 返回 `template-probe-nodejs`。 | `5f11c49d-e02a-4f28-9fb5-2e0724396aac` | 20.96 秒 |
| Linux systemd / .NET | ASP.NET Core 10.0.15，共享运行时加载 `Pilot.dll`、对应依赖描述及运行时配置，应用读取随包的版本文件，返回 `template-probe-dotnet`。 | `90c0a2f2-2fa9-4d9e-9fa2-f227e4134cdc` | 17.40 秒 |

组名由用户显式填写，留空时预览使用系统账号的同名组。执行前核对与 Agent 登记的名称、UID 和 GID。历史方案保留原内容与摘要，原先缺组的配置需重新审查并生成可派发的计划。首次测试将 .NET 归档按构建用户 UID 2001 解包，Agent 在预检的 `runtime_executable` 项阻断。将同一已校验归档以目标管理员所有权解包至独立目录后通过。测试使用仓库的可移植 .NET 样例及 Microsoft 10.0.15 Linux x64 ASP.NET Core 共享运行时。[样例](../../../backend/fixtures/project-release/samples/aspnetcore/Program.cs) · [测试用例](../../../backend/internal/application/project_service_language_linux_test.go)

复验时在真实 systemd 隔离目标配置 `NT_PDR_TEMPLATE_SYSTEMD=1`、实验 PostgreSQL 的 `NT_TEST_DATABASE_URL`、Node 的绝对路径 `NT_PDR_NODE_EXECUTABLE`，以及 .NET 的绝对路径 `NT_PDR_DOTNET_EXECUTABLE` 和便携样例发布目录 `NT_PDR_DOTNET_PILOT_DIR`。运行 `TestProjectServiceLanguageTemplateNative`。两项合计 38.36 秒，原始脱敏记录为 `.local/pdr/phase1-lab/node-template-live/verification.log`，SHA-256 为 `4A192523113DA8CAD042822BD970DDF8E999C3D98211AF42946D1762CA30F884`。

## 2026-11-24 结构化审查与固定版本

运行配置的语言模板支持粘贴 AI 草稿中的 JSON 参数，由操作者核对目录、入口、解释器、运行账号和端口。服务端按当前单元、技术栈和固定模板修订生成预览，摘要绑定项目、单元、单元版本、配置与准备要求。预览通过后可显式保存固定版本。同一单元最多保留 50 个版本，重复提交相同预览复用原版本。

`GET/POST /api/projects/{id}/units/{unitId}/runtime-templates/versions` 提供历史和固定操作，创建与审计同事务。历史入口“已审查的方案版本”可核对并显式应用旧版，现有运行配置写入会再查模板适用性、内容、摘要、当前环境 configure 权限及单元版本。运行配置进入新计划快照时包含版本引用；手工另行编辑生成独立配置。需要审批的发布仍绑定计划摘要。

结构化方案只接受内置模板参数。主机共享组件使用独立的本机来源、权限和审批流程。账号与防火墙规则由主机管理员维护。[共享环境准备与原生重启验收](PDR-09-shared-host-preparations.md)

### Windows 服务模板与实际派发

Windows 服务首次打开语言模板时，首项使用受管包装器。Go 控制台程序填写包内 EXE；Node.js、Python 填写同一制品内解释器的逻辑绝对路径、相对应用入口以及逐项启动参数。原生 SCM 模板需显式选择，入口为实现服务协议的 EXE，系统目录须与 Agent 登记值相符。两条路径均核对本地服务短名、LocalService 或 NetworkService 账户、固定显示名、手动启动、30 秒启动及 10 秒停止时限，并需要健康端口。

在真实 PostgreSQL 中，`TestProjectWindowsLanguageTemplateToDispatch` 从正常项目 API 获取默认选项，生成预览、固定方案版本、保存运行配置并创建新发布计划。Go/Node.js/Python 包装器和原生路径全部通过本地登记能力匹配和实际 Windows 派发入口的输入校验（10.50 秒）。回归逐项比较进程、参数、工作目录、账号、健康端点和制品摘要；Native 案例沿用 work 实测 V5 的短名和参数形式。`TestProjectWindowsReviewedLegacyTemplateHistory` 以旧格式存入已审查方案，确认原内容仍可按原摘要应用，当前预览拒绝重新生成旧通用方案（9.49 秒）。该回归在控制面完成，work 的实际 SCM 服务操作另见 Windows 验收记录。[API 与版本回归](../../../backend/internal/application/project_windows_templates_dispatch_test.go) · [Windows 执行记录](PDR-06-windows-service-runs.md)

Playwright 使用真实 React 表单和独立样例 API 验证 Windows Python/Node.js 默认选中包装器、预览后填入编辑器，并显式选择原生模板检查系统目录、服务短名和参数输入。未选择原生时不会显示其系统目录字段。

### Linux 项目专用运行时包

为运行时建立独立的 Linux systemd 部署单元，在 Agent 的 `serviceUnits[].scope` 设置 `environmentOnly: true`，使用该单元的固定项目、资产、账号、UID/GID 和发布目录。初始化时会绑定本地目录与 scope。准备单元和应用单元使用各自的专用目录，所配运行组需要能够读取运行时包。

1. 在准备单元的语言模板中选“准备独立运行时包”，适用于 Node.js、Python、Java 或 .NET。输入发布根目录、账号、组及 ZIP 内可执行入口。复核预览并保存固定方案，在“已审查的方案版本”中应用。
2. 上传或导入按目标架构构建的可重定位 ZIP，制品应包含运行时及所需库，入口需有执行位。建立该单元的固定版本、计划和目标绑定，按环境策略完成审批。准备计划不接收环境变量或项目密钥。
3. 在计划详情的准备面板选择目标和审批。前置检查覆盖本地授权、账号、目录权限、入口、包完整性和空间。运行取得排他资产租约后预置 ZIP，再验证 root 所有、服务组可读的版本目录。运行详情显示绑定到该次制品的完整入口路径，可复制到应用单元模板的解释器字段。
4. 重复请求复用回执。控制面丢失成功回执时可执行只读核实，中断或无法确认的任务保留占用。旧路径可继续供固定版本的应用引用。每个单元受本地执行记录数和可用空间限制。删除旧运行时包前需要由主机管理员核实应用引用。

包准备单元的许可边界排除了服务启停，制品包中的脚本不会被准备操作执行。主机级软件包管理器、系统运行时、Windows 角色服务及需要重启的安装器需要另外的变更流程。

### Windows 项目专用运行时包

在项目中创建独立的 Windows 服务模式准备单元。语言模板“准备 Windows 专用运行时包”接受固定版本 ZIP 的 .exe 入口，以及使用该运行时的服务单元 ID 和短名。消费服务必须位于同一项目、环境、目标资产，且实际服务配置使用该短名。

1. 目标管理员在 `windowsServiceUnits[].scope` 配置准备单元的身份、专用 NTFS 目录、`nativeExecutable`、系统目录 `nativeWorkingDirectory`、`runtimeConsumerUnit` 和 `runtimeConsumerName`，并将 `binding.readerSid` 绑定到消费服务的保留 SID。保持 `allowServiceExecution` 关闭。通过现有 Windows 单元预置入口初始化目录与本地日志。
2. 在准备单元内复核模板并保存为方案版本，显式应用后上传 Windows 架构相符的可重定位 ZIP，生成版本、计划并按环境策略取得审批。在计划中选择目标、检查兼容性并选择“准备到所选资产”。
3. 系统取得排他资产租约并验证消费服务绑定。Agent 校验固定摘要、PE 架构、NTFS ACL、包内入口及发布清单，然后返回“运行时已就绪”。展开记录可复制版本化 .exe 路径，供指定消费服务配置使用。完成后释放占用，服务实例修订保持原值。旧路径继续可读。
4. 丢失回执后核实时，Agent 按原请求、内容摘要、租约和 SID 重验准备结果。相同已完成版本可复验，后续经审批的准备可生成新目录。准备单元拒绝执行 SCM 指令以及应用环境变量、项目密钥和命令参数。

Linux 真 PostgreSQL 与 TLS Agent 集成验证了模板到已安装入口的链路。Windows 验证包括 PostgreSQL 中的版本化配置、消费服务归属、准备回执、下一次租约和固定入口展示。Windows 安装验收在 `work` 上以 LocalSystem 运行专用程序 `windows-env-check.exe -python`。Python 运行时 ZIP 的 SHA-256 为 `7bb80c8b16df50d808de5641cd4a32dc05b62ead95aeb4ccf08abe129255d353`。两轮租约均通过真实 NTFS ACL、发布清单、PE 和重复准备回执复验。第二轮完成后首版仍可验证，服务执行记录为空，两处专用目录均成功清理。

日期：2026-11-19。schema 134，能力版本 115。

## 配置模板

部署单元运行配置中的“从语言模板填写”按当前系统、模式和组件技术栈提供模板。覆盖 Linux systemd、Windows 服务、IIS 静态/ASP.NET 及两平台文件分发；技术栈包含 Node.js、Python、Go、Java、.NET、自定义程序和静态文件。

接口：

- `GET /api/projects/{id}/units/{unitId}/runtime-templates`
- `POST /api/projects/{id}/units/{unitId}/runtime-templates/preview`

输入固定模板标识/修订、单元版本、发布目录、制品相对入口、解释器、账号和可选健康检查端口。预览不修改配置；用户核对后填入现有编辑器，再由原运行配置接口保存并审计。模板版本或单元版本不一致返回冲突，目录越界、Windows 设备名和非法字段被拒绝。保存继续遵循环境 configure 权限、版本 CAS 和审计原子提交。

要求明确区分运行时与构建工具：Go 二进制部署不要求目标安装编译器；Python 虚拟环境需在目标兼容路径准备；Node 原生扩展需匹配目标 ABI；IIS ASP.NET Core 要求匹配的 Hosting Bundle。普通解释器和控制台程序不能直接作为原生 SCM 服务，必须另行配置经过审核的服务包装器。

## AI 草稿

“AI 协助准备方案”打开与单元绑定的个人对话，复用既有模型配置、许可、配额、消息去重、排队、取消及审计。只有具备项目管理及当前环境 configure 权限的用户可以读取 `project-unit` 上下文。

自动附加的字段仅包括项目/单元配置版本、系统、架构、技术栈、应用类型、部署方式、环境级别和模板准备要求；不附加资产地址、业务名称/说明、目录、命令参数、环境变量、密钥引用或内容。用户在发送前预览并确认摘要，配置变化要求重新确认。模型输出保存在个人对话历史，是可审查文本草稿。

系统指令要求将环境安装和共享主机变更与应用发布分开，并列出缺少的版本、路径、账号、摘要及重启要求。项目草稿上下文禁止所有执行工具。前述版本审查与专用环境包准备流程接收内置模板的结构化参数。

## 验证

`python scripts/project-release/verify-templates.py` 已通过跨平台模板单元测试及 PostgreSQL 集成测试，包含预览不写入、显式保存、权限拒绝、版本冲突、模型上下文脱敏、旧摘要拒绝、审计失败不调用模型、重复消息不重复生成、成员降权后的历史和生成访问拒绝。现有资产只读 AI 上下文回归也通过。模型为本地 HTTP 测试替身，未调用外部模型或消费真实令牌。

浏览器使用独立模拟 API 验证 Node.js 模板填写、预览、填入编辑器及保存展示；后端真实保存语义由独立 PostgreSQL 集成测试验证。schema 134 升级和完整/控制面 dump 恢复通过。平台实际部署与运行时安装验收仍由各执行适配器承担。
