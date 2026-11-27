# PDR-05 真实 systemd 服务托管基础

日期：2026-11-18。分支 dev；schema 126、能力版本 106 保持。本批新增内部 `platform/projectsystemd`，在真实 systemd 257 容器中完成服务配置、生命周期与重启恢复验证，尚未开放远端部署接口。

后续增量：私有候选到非 root 服务组可读副本的交接及真实制品链路已在[目录交接验收](PDR-05-service-publications.md)记录。下文保留本批次当时的范围。

## 实现范围

- 确定性生成 service 文件，使用 `nt-pdr-<部署单元 UUID>-<逻辑名称>.service` 专用名称；项目/单元标记和完整文件摘要组成可信回执。
- 支持安装、状态读取、停止后比较旧摘要再替换配置、显式 manager reload、启动、停止及开机启用/禁用。相同已安装配置不会隐式重启服务。
- 检查 unit 文件所有者、权限、硬链接数、摘要以及 manager 加载的实际路径、别名、瞬态属性和 drop-in。已有其他配置、配置被修改、项目归属不符或存在外部覆盖时拒绝执行。
- 写入时使用目录 inode 锁、独占临时文件、文件/目录同步和原子重命名；首次安装不覆盖已有文件。替换要求无活动/控制进程、无未完成 job 和无残留 cgroup。
- 使用非 root 应用账号、Type=exec、控制组停止、自动重启策略及频率限制；配置 NoNewPrivileges、只读系统目录、私有临时目录、空 capabilities 和内存/任务数/CPU 策略。
- 参数分别处理 systemd 引号、变量和 specifier 转义，不调用隐式 shell。unit 文件是 0644，参数和路径必须是非敏感配置；密钥与运行日志暂未接入。
- systemctl 超时或失败可能留下 manager job，返回待核对结果。状态查询可观察 job、主进程、InvocationID、重启次数和配置重载状态，不将客户端退出等同于服务动作已取消。

详细约束见[systemd 适配器说明](../../../backend/internal/platform/projectsystemd/README.md)。文件候选的应用账号访问权、持久化执行日志、远端授权及租约仍需调用层接入。

## 验收环境与命令

```powershell
python scripts/project-release/verify-systemd.py --compile-only-windows
```

使用缓存镜像 `puppeteer/deployd-systemd-test:local`，运行前解析为固定 ID `sha256:f504224a4610e614a15e9275633a785f81364c0810435b7b7e6f83ba5a723c87`，其中为 Debian 13 / systemd 257。使用不联网的一次性容器、私有 cgroup namespace、SYS_ADMIN/SYS_RESOURCE 和用于 systemd namespace 操作的非限制 seccomp 配置；没有使用 privileged 模式，也未挂载宿主 Docker socket、宿主 cgroup 或宿主目录到 manager 容器。构建容器单独使用仓库和既有 Go 缓存。

## 已通过的真实测试

1. 生成的配置经过 `systemd-analyze verify`；非 root Go 服务实际读取含空格/百分号的工作目录，逐项核对空参数、空格、引号、反斜线、美元符号、`${USER}`、`%n` 和 shell 表达式均按字面传入。
2. 安装后重复安装只确认原配置；启动 v1，运行中替换被拒绝。强杀主应用后，systemd 按策略重启，InvocationID 更新、NRestarts 增加，响应恢复正常。
3. 停止后替换到 v2，旧回执无法再启动新定义。故障版本服务虽然进入 active，但 HTTP 健康检查失败；测试编排停止故障版本、恢复旧配置、重启 v2 并重新检查响应。
4. 启用 v2 后，退出测试调用进程，服务继续运行。随后重启整个一次性容器，服务自动恢复为 active，InvocationID 与重启前不同，v2 健康响应正确；再验证禁用与停止。
5. 预存非本适配器 unit 不被接管或改写；配置篡改、错误项目回执及外部 drop-in 均被拒绝。
6. 应用忽略 SIGTERM 时，300 毫秒调用截止时间早于 systemd 的停止等待时间；返回 `ErrUncertain`，停止期间新启动被阻止，后续显式查询确认 manager 已清理进程和 cgroup。再次停止仅确认已停止状态。
7. Python 解释器运行实际 HTTP 程序，由 systemd 以非 root 身份启动、通过正文摘要健康检查，并成功停止。
8. 配置边界及转义后文件大小上限测试、相关 `go vet` 通过；Linux arm64 和 Windows amd64 交叉编译通过，未原生运行这两个目标的 systemd 适配器测试。

机器可读报告及分步日志位于被 Git 忽略的 `.local/pdr/phase1-lab/systemd-checks/`。本轮 Windows 原生拒绝测试的宿主构建产物不可见，原因未确认，未将其计入通过，也未修改系统安全设置。最终脚本显式使用 `--compile-only-windows`，在 Linux 构建容器内检查 Windows 产物存在，并在报告中记录原生验证未运行。

一次性构建/manager 容器和最初的开发验证容器已清理；原十个 Docker 实验服务保持运行。未修改数据库、前端或正式服务配置。

## 当前边界

- 本轮是真实 systemd 验证，但仍是内部适配器及测试编排；生产自动升级/回滚状态机、审批、Agent 写协议、资产/计划鉴权和 fencing 尚未接入。
- systemd 读取的非 root 应用目录与 root 执行器的私有候选目录不能直接等同。应用身份、可读权限、不可变版本目录及可写数据目录的交接仍待实现。
- 当前容器有可管理的 unified 服务 cgroup，但相应资源控制器未提供。内存/CPU/任务数属性已被 manager 接受，不能据此声称已验证其强制执行；生产远端预检必须检查实际控制器支持。
- active 只证明 manager 状态，不能代替应用健康和实例身份；配置 reload 不等同于应用重启。升级时开机启用状态必须由上层持久化并安排恢复策略。
- 尚无 unit 删除、自动接管、reset-failed、应用密钥交付、运行日志和断电/磁盘耗尽验证。manager 可在客户端超时后继续动作，不能自动换请求重跑。
- Compose、Windows 服务与 IIS 实际执行、GitHub/Jenkins 生产连接器等仍待开发或验收。

PDR-05 继续进行中，第一期整体未完成。
