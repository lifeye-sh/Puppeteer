# 项目发布 Docker 实验环境

用于一期开发、连接器和故障恢复契约的隔离测试。固定 Compose 项目名为 `nt-pdr-phase1-lab`，不启动或升级 Next Terminal 控制面，不注册生产资产。

## 启动与验证

在仓库根目录执行，要求 Python 3.11+、Docker Compose v2 和 Linux amd64 容器引擎。首次启动需要下载锁定摘要的镜像。Go 样例在无网络构建容器中编译，无第三方依赖。

```powershell
python scripts/project-release/lab.py up
python scripts/project-release/lab.py check
python scripts/project-release/lab.py status
```

`up` 等待基础服务就绪，`check` 验证实际访问和故障场景；两者成功退出才表示实验环境可用。`check` 会创建隔离样例资源、执行一次 Jenkins 构建并重启 Windows 模拟容器，适合无人操作实验环境时运行。

地址使用随机本地端口，启动后查看 `.local/pdr/phase1-lab/endpoints.json`。验证结果保存在同目录 `verification.json`，包含状态、UTC 时间、制品摘要、Jenkins 构建号和各项检查；每次检查覆盖旧结果，失败不会留下本次成功标志。失败后还应查看命令错误输出。

## 环境组成和边界

| 服务 | 实际运行内容 | 验证范围 |
|---|---|---|
| jenkins-real | 官方 Jenkins 镜像、Java 21、真实任务和归档 | 登录、CSRF、队列、构建结果、制品下载及摘要 |
| postgres | PostgreSQL 18、独立数据库和卷 | 基础就绪和 SQL；未加载平台 schema |
| python-app | Python 3.11 HTTP 进程 | `/health`，运行时及版本信息 |
| node-app | Node.js 20 HTTP 进程 | `/health`，运行时及版本信息；仅作为固定测试样例 |
| go-app | Go 编译的 Linux amd64 HTTP 程序 | `/health`，运行时及版本信息 |
| windows | Linux/Python 实现的 SCM、IIS 状态模拟器 | 版本、启停、资源归属、绑定冲突、失败和回滚状态 |
| linux | Linux/Python 实现的 systemd、Compose 状态模拟器 | 部署状态、版本及故障；不调用 systemctl/docker |
| github | 固定提交元数据和确定性 ZIP 的 HTTP 模拟器 | 提交锁定、下载及摘要；不是 Git 服务器或真实 GitHub |
| jenkins | 简化的 Jenkins HTTP 模拟器 | 固定队列、构建和制品契约 |
| gateway | 固定目标 TCP 转发 | 仅将上述地址开放到宿主机 127.0.0.1 |

真实 Jenkins 的 `pdr-sample` 任务从 GitHub 模拟器下载固定 ZIP 并归档，不编译三个语言样例。三个语言样例由 Compose 启动，尚未经过 Next Terminal 发布计划/Agent 的部署链路。实验结果不能计为该应用的生产发布功能验收。

Linux 容器不提供 Windows 内核、SCM、IIS、NTFS ACL、DPAPI、桌面会话或 MSI 行为。模拟器也不会验证 systemd PID 1、真实 Docker 发布、主机重启与原生 Windows 文件锁。需在对应真实平台补测后，才能改变公开能力及支持矩阵。参考 [Windows 容器主机要求](https://learn.microsoft.com/en-us/virtualization/windowscontainers/deploy-containers/system-requirements)。

## 凭据和连接

启动器生成 `.local/pdr/phase1-lab/lab-token`，作为本实验环境共用凭据，通过只读 Compose secret 文件传入。该目录已加入 Git 忽略；启动器不在输出或地址中打印令牌。Windows 文件访问范围仍由工作区已有 ACL 决定，不将 POSIX chmod 当作 Windows 私有 DACL 验收。

- Jenkins 用户名 `pdr-lab`，密码来自该文件；登录后可查看 `pdr-sample`。禁用匿名读取，保留 CSRF 校验；不下载插件，不连接外部 Jenkins。
- 模拟 API 使用 `Authorization: Bearer <文件内容>`，只有 `/health` 无需认证。
- PostgreSQL 数据库与用户均为 `pdr_lab`，密码来自该文件。`endpoints.json` 仅列出主机和端口，不携带连接密码。
- 需要录入应用凭据时使用已有安全凭据管理入口，不将令牌提交到源码或粘贴到聊天。此处未自动向正式项目创建凭据或资产。

内部服务在 `internal: true` 网络中。固定目标网关同时连接主机访问网络，所有公开端口绑定 127.0.0.1；不挂载宿主机 Docker socket，不使用特权容器或宿主机网络。各服务使用独立命名卷，限制了主要进程与内存资源。参考 [Docker Bridge 网络](https://docs.docker.com/engine/network/drivers/bridge/) 和 [Jenkins Docker 安装](https://www.jenkins.io/doc/book/installing/docker/)。

## 模拟接口

`GET /api/state` 查看状态，`GET /api/requests/{requestId}` 查询已持久化回执。所有模拟响应携带 `X-PDR-Simulation: true`，健康信息明确报告 `runtimeOS: linux` 和 `scope: simulation-only`。

`POST /api/commands` 示例请求体：

```json
{
  "requestId": "be94e436-4fbc-40da-9836-c18647afaa46",
  "project": "demo",
  "resource": "iis/demo",
  "action": "deploy",
  "version": "v1",
  "expectedRevision": 0,
  "binding": "demo.test:8080"
}
```

资源类型为 `scm/名称`、`iis/名称`、`systemd/名称`、`compose/名称`。动作有 deploy、start、stop、rollback、delete。名称使用小写字母开头的字母/数字/连字符，最长 32 字符；删除前必须停止。IIS 发布要求 binding，其余资源传空字符串。requestId 同请求重试返回历史结果，不同请求体返回 409；expectedRevision 不匹配返回 409。project 字段是测试状态归属标签，不是生产鉴权身份，不能用它验证实际项目 RBAC。

`POST /api/faults` 请求体 `{"resource":"iis/demo","mode":"health-failed"}` 设置该资源下一次有效执行的故障。支持 permission-denied、file-locked、health-failed、timeout-before、response-lost，以及 none。

response-lost 会在保存执行结果后断开连接；调用方应先查回执，不能因为没收到响应就换 ID 重跑。health-failed 只模拟保留旧版本，不执行真实文件或服务恢复。状态变更串行处理，历史保留最多 10 个版本，每个模拟器最多保存 512 个请求回执、100 个待注入故障；Jenkins 模拟器最多 100 个构建。达到容量返回 fixture_capacity，保留回执而不静默淘汰幂等记录。

## 停止和重置

Compose 应用配置及生命周期验收可运行 python scripts/project-release/verify-compose.py。构建容器无网络且不挂载 Docker socket；宿主固定脚本只创建/清理随机项目，验证实际非 root 应用、升级、退出故障及恢复，见[Compose 验收](../../../docs/backend/acceptance/PDR-05-compose-applications.md)。

真实 systemd 验收可运行 `python scripts/project-release/verify-systemd.py --compile-only-windows`，使用已有 systemd 测试镜像创建一次性 manager，验证启停、升级/恢复及容器重启后的自动启动。它与既有 systemd HTTP 模拟器独立；详细范围、容器权限及尚未验证部分见[systemd 验收](../../../docs/backend/acceptance/PDR-05-systemd-services.md)。

该命令也覆盖私有制品候选到服务组可读副本的权限交接、真实 UID/GID 拒绝写入、发布进程强杀及 systemd 从实际副本升级/回退，见[目录交接验收](../../../docs/backend/acceptance/PDR-05-service-publications.md)。

服务动作现已通过内部持久化日志执行；验收包含 11 次安装/替换/启停的历史回执重放、调用进程强杀后的未知占用阻断，以及 manager 容器重启后的日志读取。完整发布编排和未知占用解除仍待实现，见[操作日志验收](../../../docs/backend/acceptance/PDR-04-service-operation-journal.md)。

独立的前台进程验收可运行 `python scripts/project-release/verify-processes.py`。它使用临时隔离容器验证真实 Go 版本切换与失败回退重启、Python/Node.js 启动、健康检查及进程清理，不修改本实验环境的 Compose 服务。报告在 `.local/pdr/phase1-lab/process-checks/`；范围与限制见[前台进程验收](../../../docs/backend/acceptance/PDR-05-foreground-processes.md)。

```powershell
# 停止本实验环境，保留卷和凭据
python scripts/project-release/lab.py down

# 仅在需要重置本实验环境数据时执行，删除其命名卷
python scripts/project-release/lab.py down --volumes
python scripts/project-release/lab.py up
```

普通停止后重新启动保留模拟回执、Jenkins 及数据库记录。`--volumes` 会删除本实验环境中的这些记录；不操作其他 Compose 项目。不要在保留卷时删除或修改 lab-token，避免数据库和 Jenkins 凭据不一致。达到模拟容量时先保存所需验证报告，再主动重置本实验环境。生成的 Go 二进制、令牌和最近报告保留在本地目录。
