# Linux 发布持续运行与恢复验收

2026-11-24。开发环境为 Windows 上 Docker Desktop 的 Linux/amd64 引擎。测试使用隔离 PostgreSQL schema、HTTP 发布 API、真实 HTTPS Agent 和临时 Linux 文件系统。每轮由两个不同幂等键同时申请同一计划、同一资产，再通过正式开始入口执行已获准的运行。中途检验排队取消及 Agent 断线、重连。耗时统计覆盖接纳竞争、开始、执行与读取回执。

| 项目 | 实测 |
|---|---|
| 连续运行时长 | 2 分 2.155 秒 |
| 成功发布与修订 | 60 次，从 1 连续增长到 60 |
| 同资产并发拒绝 | 61 次，另一次已接纳运行在排队期间取消 |
| 连接中断与恢复 | 1 次，新通道继续队列中已持久化的运行 |
| 清理 | 57 个已退役候选均在磁盘上消失，最新 3 个存在且与本地日志一致 |
| 最终资产占用 | 0 |
| 单轮耗时 | P50 481 ms，P95 716 ms，最大 1.389 s |

以 `NT_PDR_SOAK=1` 选择 `TestProjectReleaseLinuxSoak`。复验脚本 `python scripts/project-release/verify-linux-preflight.py` 同时运行独立 OpenSSH 预检。不同主机与容器 CPU/内存、制品大小或目标数量都会影响这一短时基线。试点吞吐与日志容量需按其实际负载测量。

使用复验脚本的 2 CPU / 2 GiB 限额独立复跑，2 分 1.894 秒内成功 57 次、并发拒绝 58 次、排队取消 1 次，重连后最终保留 3 份、删除 54 份，资产占用为 0。P50 为 618 ms、P95 为 793 ms、最大 1.323 秒。真实 OpenSSH 与已安装助手也通过同轮验证（8.03 秒）。本地报告位于 `.local/pdr/phase1-lab/linux-preflight-soak/verification.json`。 

11 月 19 日的隔离 systemd 容器记录给出真实管理器首次部署、升级、健康失败后回退、容器重启和日志恢复。其中 `servicejob-checks/verification.json` 的原生升级/回退为 8.430 秒，重启恢复检查 0.412 秒；`service-api-checks/verification.json` 的 API + TLS Agent + systemd 测试为 37.406 秒。报告位于 `.local/pdr/phase1-lab`。11 月 24 日的 Docker Desktop 原生 Compose 生命周期另有 [Compose 发布验收](PDR-05-compose-agent-deployment.md)。

## 独立 Linux 虚拟机

本轮另建 Hyper-V 第二代虚拟机，从 Debian 官方 Debian 12 genericcloud/amd64 镜像启动。压缩包和解出的 3 GiB 原始磁盘均与发布方 SHA-512 一致。来宾分配 2 个虚拟 CPU、768 MiB 初始内存，使用 Debian 12、6.1.0-56-cloud-amd64 内核，`/proc/1/comm` 为 `systemd`，`systemd-detect-virt` 为 `microsoft`。测试通过固定 SSH 主机密钥访问。全程只重启了该来宾系统。[Debian 官方云镜像](https://cloud.debian.org/images/cloud/bookworm/latest/)

| 测试 | 实际观察 |
|---|---|
| `TestNativeServiceJobUpgradeHealthRollback` | 10.55 秒。首次安装的 Go 服务以 UID 65534 运行。故意设置错误健康摘要后恢复原健康版本，随后成功升级 v2。重放不改变 systemd 的 InvocationID。清理子进程在删除旧发布副本后遭 SIGKILL，重试从日志继续，当前及回退版本都可用。 |
| `TestProjectServiceNativeTLSDeployment` | 41.73 秒。真实项目 HTTP API、PostgreSQL、HTTPS Agent 和 systemd 管理器运行 Python HTTP 服务；验证发布前目录权限阻断、成功发布、审计失败后的未知状态核对、健康失败回退、手动回退计划、启停与受权限约束的日志脱敏。 |
| `TestProjectSSHPreflight` | 9.11 秒。真实项目请求通过固定 OpenSSH 主机公钥调用非 root 助手，核对目录、磁盘容量、内核架构和主机密钥变化后的拒绝。 |
| `TestComposeRealLifecycle` / `TestProjectComposeNativeTLSDeployment` | 18.82 秒 / 37.38 秒。Docker 29.10.0 的实际升级、回退、退出和恢复，以及固定 Node 镜像通过 TLS Agent/API 发布、受管启停、重启与失败健康探测后的恢复。 |
| `TestNativeServiceJobAfterRestart` | 发出 guest `systemctl reboot`；重启前后内核 boot ID 分别为 `b7f7d6c5-9477-4f66-bfbf-4549fd0cf8f8` 和 `3d890c94-19a2-4371-b003-086097346259`。DHCP 地址变化后，用原固定密钥重新登录。0.14 秒内核实 revision 3、v2 正常响应、服务自启动和 `STATE_DIRECTORY` 计数 6。 |

虚拟机专用运行标记为 `NT_PDR_DISPOSABLE_VM=1` 与 `NT_PDR_SERVICEJOB_TEST=1`。原生测试同时检查虚拟化标识和本地创建的 `/etc/nt-pdr-disposable-vm` 实验标记。重启后增加 `NT_PDR_SERVICEJOB_RESTART=1`。来宾初次启动遇到 init 阶段 panic，配置该 VM 的 COM1 调试串口后成功引导；上表的重启验证使用同一串口配置。Ubuntu、arm64、不同内核及物理断电未包含在这组证据中。

Compose 稳定性复验为该一次性来宾设置固定 2 GiB 内存，将 PostgreSQL 18 移到来宾内的环回接口。同一 API、Agent、Node HTTP 服务和 Docker daemon 连续跑完三轮首次部署、启停、重启、故障升级及恢复，分别为 29.51、39.11 和 30.23 秒。较小内存、跨主机隧道数据库的一轮重复运行曾出现重启结果未知并保留资产占用。隔离 PostgreSQL 的 `TestProjectComposeOperationInterruptedRestart` 另外验证了相同进程启动时间会阻断核实，观察到新启动时间后可补记成功，整个核实期间没有重发重启。

本地报告 `.local/pdr/phase1-lab/linux-vm-checks/verification.json` 包含八份原始验收日志的 SHA-256、镜像摘要、启动标识和耗时。`prep-before.log` 与 `prep-after.log` 另外记录 Debian 固定版本 python3 的主机准备回执。重启前应用与重复检查均为 `waiting_restart`，重启后的只读核实为 `ready`，耗时分别为 1.04 秒和 0.03 秒。

数据库与控制面时间有偏差时，systemd 发布及启停操作从控制面生成微秒精度 UTC 租约，应用回执和执行过期判断使用同一时钟。排队时限由创建队列的数据库判断。`TestProjectServiceRunsReservationAndReceipts` 在独立 PostgreSQL schema 中模拟数据库快 2 秒发放租约，再切至慢 2 秒提交回执，验证应用部署和服务操作均能完成，操作在截止时刻失效。

文件发布与 Compose/IIS 运维使用相同的控制面 UTC 时间判断执行租约、回执及操作状态。数据库负责排队时限。回归覆盖数据库快两秒时保留未到期的发布和运维租约，以及慢两秒时准时将过期执行标为未知、核实远端回执并释放占用。操作历史由控制面返回可核实状态。
