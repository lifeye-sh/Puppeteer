# PDR-07　Windows 11 IIS 试点

本次 Windows 验收资产为 `work`，系统为 Windows 11 专业版 x64，版本 10.0.26300。2026-11-24 在该机以 LocalSystem 运行仓库内的 `TestIISPilot`，通过 Microsoft.Web.Administration 操作原生 IIS。每个部署单元使用独立的站点、应用池、NTFS 私有根、发布根和回环端口。

| 实际运行的应用 | 健康证据 | 五次发布和目录保留 |
| --- | --- | --- |
| IIS 静态站点 | 带主机名的 HTTP 请求返回对应版本的文件内容 | 通过，73.59 秒 |
| ASP.NET Framework 4.x | IIS 处理 ASPX 请求，响应正文包含版本标记 | 通过，77.02 秒 |
| ASP.NET Core 10.0.15 | IIS 通过 ASP.NET Core Module 托管用 .NET 10 发布的样例，检查应用健康端点 | 通过，76.73 秒 |

每个模式实际执行了以下五次发布。

1. 用无法满足健康条件的首版启动，收到 `health_failed_removed`，站点恢复为初始停止状态。
2. 发布可用版本，逐字节校验健康响应。
3. 升级到第二个版本，再次校验响应。
4. 提交会导致健康检查失败的升级。执行器恢复上一版本，复查 HTTP 后返回 `health_failed_rolled_back`。
5. 发布早期内容并核实磁盘保留。保留数固定为 2，发布成功后检查私有候选目录。重复执行同一请求被阻止。

完整一轮执行耗时 227.37 秒。以上时间包含受控的失败重试，只用于复核本次验收。测试源见 [Windows 原生试点](../../../backend/internal/platform/projectiisjob/live_windows_test.go) 和 [ASP.NET Core 样例](../../../backend/fixtures/project-release/samples/aspnetcore)。

## 证书绑定和已有站点

在 work 的 LocalMachine 个人证书存储创建一天有效的试点证书，用固定证书指纹和 SNI 主机名 `release.test` 创建回环 HTTPS 绑定。第二个部署单元申请同一组绑定时被拒绝。独占站点停止后按本机显式配置采纳，随后完成五次发布（75.00 秒）。三个成功版本均使用指定证书验证 TLS 对端、主机名和实际响应正文。健康失败时恢复上一版本，原 TLS 注册仍可访问。

## 从项目 API 到 work

在 work 使用临时 PostgreSQL schema、双向 TLS 数据库连接和真实 Agent 运行 `TestProjectIISLiveAPI`，耗时 75.83 秒。测试通过项目正常 API 上传 ZIP、绑定目标、生成版本与计划、开始发布并核实回环 HTTP 站点。重复提交返回同一运行。随后依次停止、启动、重启、停止，实测站点状态依次为 stopped、healthy、healthy、stopped。每个操作的重复幂等请求均返回原记录。普通实例读取和跨模式路由分别验证成功和拒绝。测试源码见 [IIS API 实机验收](../../../backend/internal/application/project_iis_api_windows_test.go)。

再次运行时，将临时数据库时钟相对控制面依次偏移 −2、+2、−2、+2 秒。四个操作的终态、幂等回执和运行实例读数均通过，耗时 85.24 秒，发布运行 `ced52809-3f7f-463f-ae8b-02b843ba4434`。

## 本地登记与发布

在 Windows Agent 的受保护配置中为部署单元设置 `probeAssetId`、`fileUnits[].projectId`、`unitId` 和私有 `root`。对应 `iis` 配置包含模式、发布根、站点名、应用池、运行时、管线与绑定。以 LocalSystem 执行 `nt-agent --provision-windows-units` 并指定该配置。私有根和发布根必须独立，已存在的目录需通过 NTFS 权限校验。应用池身份对版本内容只有读权限。新站点的匿名访问使用应用池身份。采纳已有站点需要在本机配置 `adoptExisting`，并提供完全匹配且已停止的独占站点、池和空的受保护 bootstrap 目录。

从项目部署单元上传 ZIP，设置与本机登记一致的 Windows x64 运行配置、绑定和健康路径，创建发布版本和固定计划，再从计划详情选择资产执行。环境审批、目标授权、Agent 本地登记和资产占用均在执行时校验。回退入口根据历史制品、历史站点配置和健康检查生成新计划，执行时采用当前环境的审批策略。

IIS 角色、ASP.NET 4.x 和 ASP.NET Core Hosting Bundle 是独立的主机准备事项。试点安装了 Microsoft 发布的 Hosting Bundle 并校验下载摘要和签名。[Microsoft Hosting Bundle 说明](https://learn.microsoft.com/en-us/aspnet/core/host-and-deploy/iis/hosting-bundle?view=aspnetcore-10.0)

## 验收边界

应用模式、证书绑定和项目 API 分别按以上实际执行场景验收。Windows Server 及其他 Windows 版本未列入本次支持矩阵。
