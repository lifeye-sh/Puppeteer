# PDR-01 目标资产关联与基础检查验收

日期：2026-11-17。分支 `dev`；源码候选 beta0.12，schema 113，能力版本 93。未提交、推送或发布，未升级现有运行环境。

本文件保留目标资产批次的验收时点。后续成员协作已实现，当前 schema 114 / 能力版本 94，见[成员验收](PDR-01-members.md)。

## 本批交付

- 部署单元新增“目标资产”面板，支持授权资产分页搜索、关联、解除关联、手动检查及 15 秒刷新。
- 候选资产复用现有门户的有效授权范围；保存时另检查访问策略，禁止借助项目权限访问未授权资产。
- 检查报告实时复查启用状态、个人/部门/资源组授权、有效期及访问策略。不可访问时隐藏资产 ID、名称、地址和协议。
- 关联写操作检查单元版本，与项目归档共用行锁；成功后同时更新单元及项目版本。审计失败整体回滚。
- 单元最多关联 100 项，禁止重复关联和跨项目挂接；删除单元清理其关联。失去资产权限后仍能解除自己的关联。
- schema 113 新增 `release_unit_targets`。引用资源登记身份及固定 asset 类型，兼容现有资产删除会清理明细、保留登记记录的行为。M19 不修改 M03 资产数据。

`projects.targets` 可用；`projects.deploy` 仍未实现。报告 scope 为 inventory-only，ready 始终 false，不执行网络连接或远端命令。

## 已执行验证

| 检查 | 结果 |
|---|---|
| Go 项目回归与静态检查 | 通过；projectrelease、application，以及选定备份测试；go vet 通过 |
| 权限与信息隔离 | 通过；跨用户/管理员项目访问拒绝，未授权关联拒绝，候选列表不返回凭据，跨项目单元及关联 ID 拒绝 |
| 动态授权 | 通过；策略拒绝、授权撤销、部门资源组授权到期、资产停用及删除后，报告隐藏资产信息 |
| 并发与归档 | 通过；同版本并发关联仅一成功，重复关联及旧版本拒绝，归档后关联和解除均拒绝 |
| 事务审计 | 通过；绑定及解除的审计故障注入均回滚，单元与项目版本保持一致；审计不复制主机及名称 |
| 已有资产回归 | TestR03ResourceScopeAndGroupChanges 通过，保持部门/组层级及资产管理既有规则 |
| 迁移和恢复 | 110→111→112→113 及 PG18 dump/restore 通过；关联、单元和资产关系恢复，引用约束及单元删除级联有效 |
| 基础检查语义 | Linux/Windows × SSH/RDP/VNC/Telnet 测试通过；不从协议推断系统或架构，执行器始终阻断，Telnet 不作为部署通道 |
| 前端 | TypeScript、Vite 构建、6 项导航测试通过；保留既有大块体积提示 |
| 浏览器实操 | 创建测试会话后搜索 RDP 资产、关联成功、重复按钮禁用、展开报告；停用资产后隐藏信息及移出候选；解除失效关联成功，刷新重开仍为零关联 |
| 目视与控制台 | 1440×1000 下目标面板、表格和报告无明显遮挡；无新增运行时异常，只有原有 i18next zh 回退提示 |

测试在独立 Docker 网络、PostgreSQL 和本机临时 API/Vite 中运行。没有连接测试资产地址，没有修改真实服务或 IIS。临时浏览器、进程、容器和网络已清理。截图保留于本地忽略目录 `output/playwright/pdr-targets.png`。

主要复验入口：

- 设置隔离 `NT_TEST_DATABASE_URL` 后，运行 `go test ./internal/modules/projectrelease ./internal/application -run 'TestProject|TestBasicTarget|TestR03ResourceScopeAndGroupChanges' -count=1 -timeout=4m`。
- `PDR_TEST_CONTAINER` 指向专用 `puppeteer-pdr-dev-*` 容器后运行 `python tests/project_release_migration_test.py`。
- 运行 TypeScript、Vite build、`node --test tests/backend-navigation.test.mjs` 和 `node scripts/version.mjs --check`。

本批未运行全仓所有测试。完整模块文档检查仍受原有 `mail-enabled.officialDefault` 来源信息缺失影响；没有伪造其来源。五张项目表的 M19 唯一所有权另行检查。

## 交付边界和下一批

当前报告只表示请求时点的清单及授权检查。系统、架构、运行时版本、磁盘、部署目录权限、Windows 服务/IIS 依赖尚无可信远端证据，不可据此执行发布。现有连接 Agent 也不自动视为项目部署 Agent。

团队成员与授权交集、环境变量/密钥和运行配置仍待实现；完整预检、制品、脚本、受控执行器和发布恢复链路按 PDR 计划继续推进。第一期整体尚未完成。
