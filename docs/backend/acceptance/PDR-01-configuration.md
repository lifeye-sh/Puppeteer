# PDR-01 配置定义验收

日期：2026-11-17。分支：`dev`。源码候选 beta0.12，schema 112，能力版本 92。未提交或发布镜像，未部署到现有运行环境。

本文件保留配置定义验收时点。后续目标资产关联已实现，当前 schema 113 / 能力版本 93，见[目标资产验收](PDR-01-targets.md)。

## 本批交付

- 新增 `/projects/{id}` 项目配置页，通过“我的项目 → 配置”进入。
- 组件、环境、部署单元定义的创建、读取、编辑和删除，前后端真实接口贯通。
- 组件声明应用类型和技术栈；环境声明开发、测试、预发布或生产分类。
- 部署单元关联同项目组件及环境，声明 Linux / Windows、amd64 / arm64 和运行方式。
- 统一目录驱动页面筛选和服务端兼容校验，包含 systemd、Windows 服务、IIS 三类模式、任务、桌面、文件分发及 Linux Compose。
- 延续所有者隔离（包括管理员）、角色操作权限、乐观版本检查、归档保护和事务审计。
- 数据库复合外键禁止跨项目引用；引用中禁止删除；组件修改不能破坏已有部署单元兼容性。
- 子记录变更递增父项目版本，与项目归档共用锁协议；审计失败整体回滚。

`projects.configure` 表示配置定义可用，`projects.deploy` 仍为 `not_implemented`。这些选项不证明实际资产、运行时或执行通道已通过认证。团队、环境变量/密钥、资产绑定、制品、脚本及执行器未在本批交付，PDR-01 和第一期仍在进行中。

接口和并发约定见[实施契约](../implementation/project-release-v1.md)。

## 验证证据

| 检查 | 结果及范围 |
|---|---|
| 配置兼容单元测试 | 通过；Linux/Windows、IIS、任务、桌面、Compose、静态类型及非法架构组合 |
| PostgreSQL API 集成 | 通过；个人项目回归、跨用户/管理员隔离、跨项目引用、复合外键、引用删除保护、组件兼容更新 |
| 并发与版本 | 通过；归档与新增组件竞争仅一成功；子记录旧版本更新/删除拒绝；失败操作不递增父项目版本 |
| 审计故障注入 | 通过；拒绝环境更新审计后返回 503，环境内容/版本及父项目版本均回滚；日志不复制正文 |
| 迁移与恢复 | 通过；110→111→112 增量迁移，旧用户保留，PG18 dump/restore 后项目、配置引用、权限和迁移历史完整，引用删除约束仍有效 |
| go vet | 通过；projectrelease、application |
| TypeScript、前端构建 | 通过；保留已有 chunk 大于 500 kB 的构建提示 |
| 导航 | 6 项测试通过；动态项目详情定位到“我的项目”，权限及能力过滤保持有效 |
| 浏览器真实操作 | 通过；创建项目、Node.js Web 组件、测试环境、Windows 服务定义；刷新后读取、编辑回填与保存；引用组件删除返回 409，页面提示并保留记录 |
| 浏览器模式筛选 | Node.js Web + Windows 仅显示文件分发、Windows 服务、IIS 反向代理，不显示 systemd / IIS ASP.NET |
| 页面目视检查 | 1440×1000 桌面列表完整可见；较窄视口通过表格内部横向滚动访问其余列 |
| 浏览器日志 | 无新增运行时异常；出现预期的登录前 401、引用删除 409，以及原有 i18next 的 zh 回退提示 |
| 版本与数据所有权 | beta0.12 / schema 112 / capabilities 92 一致；四张表均归 M19 独占 |

Go 验证使用：`go test ./internal/modules/projectrelease ./internal/modules/backup ./internal/application -run 'TestProject|TestUnitCompatibility|TestComponentAndEnvironment|TestBackupSchema' -count=1 -timeout=4m`，并设置独立 `NT_TEST_DATABASE_URL`。这不是全仓测试结果。

迁移测试入口：`PDR_TEST_CONTAINER` 指向专用 `puppeteer-pdr-dev-*` PostgreSQL 容器后运行 `python tests/project_release_migration_test.py`。前端入口：TypeScript 无输出检查、`node --test tests/backend-navigation.test.mjs`、Vite build 和 `node scripts/version.mjs --check`。

本地截图位于忽略目录 `output/playwright/pdr-configuration.png`。浏览器使用独立网络、PostgreSQL、临时 API 和只监听本机的 Vite；测试完成后这些临时进程、容器及网络已清理。未操作真实 Windows 服务、IIS 站点或生产资产。

完整模块文档检查仍受既有 `system-property-catalog.json` 缺少 `mail-enabled.officialDefault` 来源信息影响，见[首批记录](PDR-00-01.md)。本批不伪造默认值来源或批量生成历史文档。

## 下一批

补齐项目成员与权限交集、环境运行配置、部署单元资产关联与预检契约；并推进 PDR-00 受控 Windows 测试资产验证。之后进入 PDR-02 制品与版本、PDR-03 执行器基础。实际发布必须等待完整执行、失败恢复和权限复查链路验收。
