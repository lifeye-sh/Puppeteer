# PDR-01 发布目录、服务与 IIS 专用配置

日期：2026-11-18。分支 dev；schema 126、能力版本 106 保持不变。本批扩展既有运行配置 JSON、页面、固定计划和控制面预检，没有数据库迁移，不开放部署执行。

## 已交付

`GET/PUT /api/projects/{id}/units/{unitId}/runtime` 的 `config` 新增可选 `deployment`。继续使用现有项目权限、父项目锁、单元版本、归档保护及同事务审计；删除运行配置时一并清除专用定义。

| 定义 | 字段与规则 |
|---|---|
| 通用目录 | directory 为目标系统绝对路径，拒绝根目录、路径穿越、重复/末尾分隔符、Windows UNC/设备路径/ADS/保留名；retainVersions 为 1–20 |
| 文件分发 | 只接受通用目录与版本保留定义 |
| systemd | name 不含 .service；已有 user、可选 group；restart 为 no/on-failure/always；enabled 定义是否随系统启动 |
| Windows 服务 | name、displayName、startMode（automatic/manual/delayed-auto）；account 仅 LocalService/NetworkService/LocalSystem，不接受密码或域账户 |
| IIS 静态 / ASP.NET | siteName、applicationPool、managedRuntimeVersion（none/v4.0）、pipelineMode（Integrated/Classic）及 1–16 个绑定；静态站点要求 none；none 要求 Integrated |
| IIS 绑定 | http/https、规范 IP 或 *、1–65535 端口、可选小写 DNS 主机名；HTTPS 要求 40 位大写十六进制证书指纹；SNI 要求非 IP 的 DNS 名称；HTTP 禁止证书与 SNI；拒绝完全重复绑定 |

服务、站点及应用池名称暂使用产品子集：小写字母开头，最多 63 位小写字母/数字/连字符。Windows 显示名称允许中文，最长 120 个 Unicode 字符。Linux 用户/组使用最多 32 位的小写系统账户名子集。

不允许混入其他运行方式的配置。Compose、IIS 代理、任务和桌面专用定义尚未开放；已有基础运行配置不受影响。未知 JSON 字段继续拒绝。

运行配置抽屉提供目录与专用字段表单及只读摘要；可先只保存基础参数，缺失发布定义会在预检中阻断。IIS 表单将主机名转为小写、指纹转为大写，切回 HTTP 时从提交结果清除证书与 SNI。固定计划详情展示当时保存的目录和服务/站点配置。

## 计划和预检兼容性

`deployment` 使用 `omitempty`；未配置时 JSON 字段顺序及内容与旧 RuntimeConfig 一致，不改变既有计划摘要。保存后的新字段自然进入计划 SHA-256，修改当前服务名称或目录不会覆盖历史快照。篡改快照中的专用字段会导致摘要校验失败（409）。

预检新增 `deployment-definition`：缺少/无效定义为 blocked，格式有效为 passed。此处 passed 只说明控制面配置格式，报告整体仍 `ready=false`；实际目录权限、服务归属、账户存在性、证书与监听冲突仍待远端核验。旧预检历史按原记录保留，不回填新检查结论；重新预检产生新记录。

## 验证

- 发布领域单元测试通过：目录和平台边界、模式互斥、服务名称/账户/恢复策略、CLR 与管道组合、绑定数量/重复、IPv4/IPv6 规范形式、SNI/证书约束、旧配置序列化及新字段摘要绑定。
- Docker PostgreSQL 18 独立临时数据库中的 9 项 Runtime/Plans/Preflight/Deployment API 测试通过（56.401 秒）；增加 Windows 定义用例后，Deployment 三项测试及其中 Windows 服务/IIS 静态/IIS ASP.NET 三个子场景通过（18.566 秒）。两轮都实际执行，没有因数据库缺失而跳过。
- API 验证包括保存回读、旧版本冲突、查看者拒写、未知字段拒绝、模式互斥、无效绑定不递增版本、旧计划摘要保持、当前配置漂移、新快照篡改拒绝，以及既有权限/并发/审计失败回滚回归。
- `go vet ./internal/modules/projectrelease ./internal/application`、TypeScript 检查及 Vite 生产构建通过。构建仍有既有大 chunk 提示。
- Playwright 在真实浏览器的隔离表单中验证中文目录、主机名/指纹规范化、HTTPS/SNI 保存及切回 HTTP 后清除 TLS 字段。浏览器使用实际表单组件及提交规范化函数，没有连接生产 API；API 持久化另由上述真实 PostgreSQL HTTP 测试覆盖。临时页面有 favicon 404；调整排版触发热更新时，临时入口另出现重复 createRoot 警告。已检查最终表单排版，但不将隔离表单检查计为完整页面端到端验收。

测试使用 `nt-pdr-phase1-lab` 的 PostgreSQL，另建 `pdr_deployment_20261118` 临时数据库；每项测试隔离 schema，结束后删除临时数据库。原实验数据库、Jenkins 和其他模拟容器保留。

复验命令（先设置隔离的 `NT_TEST_DATABASE_URL`）：

```sh
go test ./internal/modules/projectrelease -count=1
go test ./internal/application -run '^TestProject(Runtime|Deployment|Plans|Preflight)' -count=1
go vet ./internal/modules/projectrelease ./internal/application
node node_modules/typescript/bin/tsc -p tsconfig.app.json
node node_modules/vite/bin/vite.js build
```

Go 命令在 backend 目录执行，Node 命令在仓库根目录执行。

## 尚未交付

本批不创建目录/服务/站点，不执行版本清理，也不验证真实系统权限。保留数只是目标策略，后续清理必须保护活动和历史引用；目标目录仍需执行器检查归属、符号链接/重解析点、ACL 和空间。Windows 普通控制台及 Node/Python 程序还需要已验证的服务包装器；配置服务名称本身不使其具备 SCM 服务协议。

IIS 只定义独立站点与应用池意图，不授予接管现有资源的权限。证书按目标机器 LocalMachine/My 中已有指纹引用，不导入私钥；证书有效期/私钥访问、HTTP.sys 绑定重叠、应用池共享影响及主机环境能力尚需远端预检。未实现站点应用子路径、证书自动申请、包装器、Compose、环境级角色和真实部署执行，第一期整体仍在开发中。

字段语义参考：[systemd.service](https://freedesktop.org/software/systemd/man/latest/systemd.service.html)、[systemd.exec](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec)、[IIS 应用池配置](https://learn.microsoft.com/en-us/iis/configuration/system.applicationhost/applicationpools/add)。本产品接受的字段及组合以上述校验为准，配置有效不等于相应平台已经验收。
