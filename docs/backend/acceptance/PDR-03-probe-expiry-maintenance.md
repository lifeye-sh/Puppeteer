# PDR-03 探测运行过期维护验收

日期：2026-11-18。分支 `dev`，源码候选 beta0.12，schema 125，能力版本仍为 103。未提交、推送、发布或升级既有运行环境。

## 本批交付

- 在既有 `StartBackgroundServices` 中注册 `RunProjectProbeMaintenance`，启动和维护恢复后立即处理到期记录，后续每次处理完成等待 5 秒；暂停维护时取消并等待真实退出。
- `ExpiredProbeRuns` 提供内部键集分页，数据库时钟决定候选是否到期，端口上限 100 条；应用每轮 25 条、总上下文 5 秒、每条最多 1 秒。同一循环不并行重叠处理批次。
- `ExpireAvailable` 按项目→运行/步骤顺序加锁，SKIP LOCKED 跳过正在操作的记录；取得锁后重新校验请求、状态和数据库时限。多个扫描实例竞争不会重复提交事件。
- queued 到期转 cancelled 并释放排队占用；running 到期转 unknown 并保留资产占用。未到期、已完成及已有 unknown 不被重写，不自动重新排队或发出远端请求。
- 每条状态、事件和审计独立事务。坏请求、审计故障和超时保留原状态；游标继续前进，扫到末尾后从头再试，避免第一页坏记录阻塞后续工作。取消中断未提交事务，已完成的其他事务保留。
- 归档项目、停用用户或资产不阻止系统过期清理；清理只能改变控制面状态，不能借此执行远端操作。扫描日志只包含计数，不输出原始错误、请求、凭据或记录内容。
- schema 125 增加 `release_probe_steps(project_id,run_id)` 上仅覆盖 queued/running 的部分索引。unknown 继续由已有资产唯一索引占用，不进入过期候选。没有新增表，M19 仍二十张表。

扫描是最终处理机制，不承诺固定延迟；积压、持锁或持续数据库故障会延迟处理。未知结果核对仍未实现，因此不会自动释放 unknown 的占用，也不能将本批交付视为远端停止保证。

## 验证

| 检查 | 结果 |
|---|---|
| 首轮新增集成 | 三组 `TestProjectProbeMaintenance` 通过（16.887 秒），随后补充停用/归档与真实周期处理断言 |
| 分页及坏记录 | 33 条真实计划下排队记录形成两页到期候选；首条请求摘要损坏不阻断后一页，恢复正确摘要后下一轮可处理；未到期、终态和已有 unknown 不被扫描重写 |
| 锁和并发 | 项目锁及步骤锁均能跳过；步骤锁不阻断后续记录；两个并发 ExpireAvailable 只增加一个状态事件 |
| 审计事务 | 注入审计失败，状态仍 queued 且没有遗留事件；解除故障后正常处理；失败记录不释放占用 |
| 生命周期 | 实际启动后台管理器，阻塞扫描审计后暂停，取消未提交事务；恢复后立即追赶；新增到期记录由后续周期处理，无需再次启动 |
| 完整项目与恢复回归 | `TestProject`、`TestAgentProbeBinding`、`TestR11Maintenance`、`TestR11RestoreQuarantine`、`TestR16RestoreServices` 全部通过（220.709 秒），包含最终补充的停用用户/资产、归档项目及周期处理用例 |
| 模块与静态检查 | projectrelease、projectrunner、backup 包测试通过；projectrelease、application、backup 的 go vet 通过 |
| 迁移及原始恢复 | PostgreSQL 18 从 schema 110 升级到 125，完整及控制面 pg_dump/pg_restore 保留新索引、探测运行、绑定及历史引用保护，通过（93.120 秒） |
| 模块登记 | M19 二十张表唯一所有权、ExpiredProbeRuns/ExpireAvailable 内部端口及相关文档链接检查通过 |
| 版本 | beta0.12 / schema 125 / capabilities 103 源码元数据一致，未发布镜像 |

## 复验与边界

隔离设置 `NT_TEST_DATABASE_URL` 后，从 backend 执行：

```sh
go test ./internal/application -run 'TestProject|TestAgentProbeBinding|TestR11Maintenance|TestR11RestoreQuarantine|TestR16RestoreServices' -count=1
go test ./internal/modules/projectrelease ./internal/platform/projectrunner ./internal/modules/backup -count=1
go vet ./internal/modules/projectrelease ./internal/application ./internal/modules/backup
```

定向验证使用 `-run TestProjectProbeMaintenance`。迁移测试将 `PDR_TEST_CONTAINER` 指向 `puppeteer-pdr-dev-` 前缀的专用容器后运行 `python tests/project_release_migration_test.py`。测试通过移动完整请求时间窗口并重算摘要构造过期，生产接口不接受客户端时钟。周期验证使用真实后台循环；事务取消验证通过数据库锁观察确认扫描已进入审计。

没有新增探测触发 API、前端页面或部署写操作，没有运行目标资产上的程序；Windows Agent 安装限制保持。下一步继续用户运行入口、可见历史/日志和未知结果核对。原始 dump 恢复只验证数据保存，应用恢复隔离仍由 Go 集成测试单独覆盖。

没有前端代码变化，未重复前端构建和浏览器验收；未运行全仓全部测试。完整模块文档生成仍有既有 `mail-enabled` 官方默认来源缺失问题，新增模块端口、表归属与文档链接另行检查。验收后清理本轮专用 PostgreSQL 容器和网络，保留既有服务及构建缓存。
