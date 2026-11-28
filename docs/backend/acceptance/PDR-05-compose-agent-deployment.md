# Linux Agent 的 Compose 发布

2026-11-24。入口位于项目的部署单元 → 运行配置 → 发布计划详情 → Compose 发布。

## 准备制品和资产

1. 保存 Linux / Docker Compose 运行配置。镜像使用完整的仓库名与 SHA-256，服务使用非 root UID 和 GID。
2. 在已保存的运行配置中下载 `compose-release.json`，将它放在 ZIP 根目录。上传 ZIP、固定单元制品和版本组合，再生成计划。容器的业务文件来自缓存的固定镜像，ZIP 内的其他文件只保存在 Agent 私有目录。镜像、参数、端口和资源配置均进入计划摘要。
3. 在目标 Linux 主机准备本地 Docker CLI、Compose 插件、受管镜像，以及管理员控制的专用 CLI 配置和工作目录。Agent 需要访问本地 Unix socket。下例中的 `root` 与计划的发布目录一致，四个 Docker 设置全部来自 Agent 本机配置。

```json
{
  "fileUnits": [
    {
      "projectId": "<项目 UUID>",
      "unitId": "<部署单元 UUID>",
      "root": "/srv/nt/releases/orders",
      "compose": {
        "Binary": "/usr/bin/docker",
        "Endpoint": "unix:///var/run/docker.sock",
        "ConfigDirectory": "/etc/nt-agent/docker-config",
        "WorkDirectory": "/var/lib/nt-agent/compose-work"
      }
    }
  ]
}
```

4. 用 `nt-agent -config /path/to/private-agent.json -init-file-units` 初始化私有根并启动已绑定资产的 Agent。文件单元与 Compose 单元有独立的本地能力声明。创建、开始、审批及运维核对沿用项目成员、环境动作和资产访问检查。
5. 各服务须有镜像自带的 HEALTHCHECK，或有计划指定的 TCP/HTTP 健康检查。后者必须对应此单元发布到 127.0.0.1 或 0.0.0.0 的 TCP 端口。未指定主机探测的服务需要镜像健康检查。执行器核对实际容器归属、镜像、端口映射、运行状态和资源约束后提交成功回执。有变量的环境会在当前执行入口被阻断。

## 升级、核对与回退

更新配置、制品和版本后，在新计划中重新审批并发布。当前支持服务名集合保持一致的版本升级。Agent 持有目录锁并在请求 Docker 之前持久化意图。网络中断或证据不一致时保留未知状态与资产占用。若已确认完整候选的应用健康失败，Agent 在调用 Docker 前保存恢复意图。首装清除本次拥有的资源，升级恢复上一健康配置并复查健康。控制面验证恢复的制品摘要后记录 failed、递增版本序号并释放占用。恢复失败继续保留未知状态。运维人员可核实已完成结果或补全记录。补全操作检查已选制品、完整文件、容器与当前健康状态，仅补写已成立的终态。需要修复的容器由目标机运维人员检查并恢复到请求的固定版本后重新核对。

当前终态运行详情提供“核实当前容器状态”。支持运维协议的 Agent 还能在此处启动、停止或重启整个受管 Compose 项目。每次操作持有资产级互斥占用，绑定当前部署修订和固定容器定义，保留操作审计。Agent 在操作前保存容器 ID 和上次启动时间。重启须验证同一批容器均出现新的启动时间，并通过应用健康检查。过期后的核实只读现有资源。能证明未接收的操作记录为失败，已达到目标的操作可补记成功，证据不足继续占用资产。控制面核对最新修订、资产占用、恢复隔离和当前运维权限，并审计本次读取。页面展示目标 Agent 的观测时间以及当前容器健康、已停止、已确认不健康、失败已清除或上一版本健康的核验结果；查询失败保留历史状态。

成功历史运行可准备回退计划。服务端在同一事务中恢复历史制品、Compose 定义和健康检查，并根据当前环境生成新计划。页面的准备操作不触及主机。发布该计划需重新通过当前权限和审批。

新 Linux Agent 协商本地保留能力。成功发布后按计划清理受管目录中较早的 ZIP 展开副本，至少保护当前与紧邻上一版，保留历史运行和控制面制品。清理依据本地回执复核归属，在执行日志中持久化意图，然后由选择器锁保护移动和移除。中断后可在下一次成功发布时继续。清理结果显示在运行详情。Docker 镜像、网络、容器和用户数据卷不参与文件保留清理。旧 Agent 保持原有文件发布行为。

## 验证

- `TestComposeReleaseFencingHealthAndRecovery` 覆盖计划与 ZIP 不同、文件单元越界、去重、升级、健康失败、禁止重发以及核对恢复。
- `TestFileAndComposeRetainPriorAndRecoverDeferredCleanup` 覆盖两个模式的当前和上一版本保护，以及中断后继续清理。
- `TestComposeFailedRecoveryAndSubsequentUpgrade` 与 `TestProjectComposeVerifiedFailureReleasesReservation` 核验首装失败清除、升级健康失败回到上一版、后续新发布及实际占用释放。
- `TestProjectComposeAPIAgentDispatch` 通过临时 PostgreSQL schema、真实 HTTPS API、TLS Agent 通道和受控 Docker CLI 响应运行。检查历史、开始、重复请求及新回退计划。
- 原生 `TestComposeRealLifecycle` 在 Windows / Docker Desktop 的 Linux 容器中完成首次部署、升级、旧配置拒绝、显式回退、停止、恢复、真实退出码 9 及失败恢复。此次运行耗时 73.40 秒，随机 Compose 项目由测试清理。

- Edge 无头浏览器在仅监听本机回环的验收页上打开真实运行详情，分别覆盖 Compose、IIS 的取消确认、启动、停止、重启、结果历史和当前状态。两种模式各通过 5 个场景，涵盖有权限、只读、权限读取失败、提交时撤权和缓存历史失效。页面使用模拟 API，主机执行的验收见下文。
- `TestProjectComposeOperations` 验证 API 操作幂等、启停和重启、独占租约、历史修订阻断、过期未接收操作的核实和后续发布。
- 独立 Hyper-V Debian 12/amd64 来宾中的 Docker 29.10.0、Compose v5.8.0 通过 `TestComposeRealLifecycle`（18.82 秒）。`TestProjectComposeNativeTLSDeployment`（37.38 秒）使用固定摘要的 Node 镜像、来宾本地 Docker socket、TLS Agent、项目 API 和 PostgreSQL，验证实际 HTTP 服务发布、停止、再次启动、容器进程重启，以及将探测路径改为返回 HTTP 503 后自动恢复上一健康配置。将来宾固定为 2 GiB 并使用来宾内 PostgreSQL 18 后，整条测试连续通过三次。来宾重启后的 systemd 证据见 [Linux 发布验收](PDR-11-linux-release-verification.md)。

容器增删改名、命名数据卷、环境变量注入和远程注册表拉取仍按本节的制品与主机约束处理。
