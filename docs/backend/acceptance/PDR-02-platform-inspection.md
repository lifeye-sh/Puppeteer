# PDR-02 制品 PE/ELF 头检查验收

日期：2026-11-17。分支 `dev`；源码候选 beta0.12，schema 119，能力版本 99。未提交、推送或发布，未升级现有运行环境。

## 交付

- ZIP 上传时读取普通文件的有限头部，识别原生 PE/ELF 的机器架构与平台证据；明确冲突返回 `422 artifact_platform_conflict`，不落库。
- 文件仍完整读取并校验 ZIP CRC、展开大小和路径约束；每个文件最多保留 64 KiB 头部。报告最多展示 50 条证据，但全部文件参与判定，截断之后的冲突仍阻止上传和选择，并保留首个冲突路径。
- 报告区分“头信息匹配”“无原生证据”“需复核”“平台冲突”。旧制品保持“未检查”，所有者/维护者可重新检查；查看者只读，归档项目禁止重新检查。
- 托管 PE 不依据 PE 机器字段推断 AnyCPU 或目标系统，明确进入复核。脚本、静态资源等无原生证据不冒充平台验证成功。
- 部署单元候选排除已知冲突制品；保存引用时重新读取内容、验证 SHA-256 和原生头，缓存报告不能绕过检查。
- 旧制品重新检查发现冲突时保留原文件、声明和已有固定引用，允许用户显式解除引用；禁止再次选择冲突制品。
- 检查报告、项目版本和 `project.artifacts.inspected` 审计在同一事务写入；审计失败回滚。接口使用既有权限、父项目锁、严格 JSON 和重型操作并发限制。
- schema 119 新增可空 `release_artifacts.platform_report` JSONB；完整备份与控制面恢复保留报告，旧记录不会被迁移假定为已通过检查。

## 验证

| 检查 | 结果 |
|---|---|
| 原生头单元测试 | PE32/PE32+、amd64/arm64/x86、托管 PE、ELF、错误 OS/架构、外部 ABI、截断/越界头、混合平台、脚本、证据截断和内存上限通过 |
| 真实编译产物 | Go 交叉编译 Windows/Linux × amd64/arm64 四个程序，打包后通过检查；设置 `NT_PDR_BINARY_FIXTURES`，真实文件测试未跳过，未执行任何样本 |
| 后端回归 | 本轮 `go test ./internal/application -run TestProject -count=1` 通过（105.992 秒）；随后新增与调整检查代码后，项目制品检查集成测试再次通过（6.190 秒） |
| 模块与静态检查 | 最终 projectrelease 包测试通过（0.347 秒，含真实编译产物）；backup 包测试、projectrelease/backup/application 的 go vet 通过 |
| 权限与事务 | 所有者/维护者写、查看者只读、外部用户隔离、归档禁写、未知 JSON 字段拒绝；审计失败回滚报告及版本通过 |
| 完整性与历史兼容 | 错误声明上传拒绝；旧冲突制品可保存检查报告但不自动解除已有引用；伪造匹配缓存仍被保存引用时的重新检查拒绝；损坏内容拒绝通过 |
| 升级与恢复 | PostgreSQL 18 从 schema 110 升级至 119，旧报告为 null；完整与控制面 pg_dump/pg_restore 保留报告和固定引用（91.781 秒） |
| 前端与版本 | TypeScript、Vite build（11.29 秒）、6 项导航测试及 schema 119 / capability 99 版本一致性检查通过 |
| 浏览器重新检查 | 两个真实 Windows Go 程序 ZIP 预置为旧记录；amd64 声明匹配包从“未检查”变为“头信息匹配”，错误声明的 arm64 包变为“平台冲突”，详情显示 app.exe 的实际架构 |
| 浏览器固定引用 | Windows amd64 单元候选仅有匹配包，冲突包被排除；保存引用成功，单元显示“已选择”，抽屉显示固定 ID、SHA-256 及 PE/amd64 检查明细 |
| 目视与登记 | 1440×1100 制品报告抽屉目视检查通过；M19 十一张表所有权与新增审计登记检查通过 |

浏览器使用隔离测试账号及临时 PostgreSQL/API/Vite。由于浏览器工具本地上传路径限制，ZIP 通过隔离数据库预置，重新检查和选择均通过真实 UI/API 完成；上传拒绝由后端集成测试覆盖。

复验：配置隔离 `NT_TEST_DATABASE_URL` 后运行 Go 项目测试；将上述四种编译产物放入目录并设置 `NT_PDR_BINARY_FIXTURES`，运行 projectrelease 包测试。设置 `PDR_TEST_CONTAINER` 指向专用测试数据库容器，运行 `python tests/project_release_migration_test.py`。

## 边界与后续

“头信息匹配”仅表示已识别的原生头没有发现声明冲突，不等于整个制品可运行。尚未验证系统库、解释器、Node.js/Python 依赖、Go 动态链接依赖、完整 ABI、签名、托管程序集 CLR 标志/ReadyToRun、嵌套归档或目标资产环境。未知和需复核报告允许保存定义，不作为部署就绪结论。没有连接资产、安装运行环境或启动 Windows 服务/IIS/应用程序。

解析依据：[Microsoft PE 格式](https://learn.microsoft.com/en-us/windows/win32/debug/pe-format) 与 [System V ELF Header](https://gabi.xinuos.com/v42/elf/02-eheader.html)。

版本组合、发布计划引用、自动保留策略及完整兼容预检仍待完成，PDR-02 与第一期均未整体完成。未运行全仓全部测试；Vite 仍有既有大 chunk 提示，完整模块文档检查仍被既有 `mail-enabled.officialDefault` 来源缺失阻断，未修改无关配置。

验收后关闭临时浏览器与 Vite，删除本轮专用 API/数据库容器及网络，保留既有服务及构建缓存。
