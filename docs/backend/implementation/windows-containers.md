# Windows 容器发布

在项目中创建 Windows / amd64 部署单元，模式选择「Windows 容器」。一个单元对应目标资产上的一个容器服务。Agent 使用目标机本地 Windows Docker Engine，镜像由目标机管理员提前拉取。控制台可检查兼容性、发布、继续中断操作，或从包含上一健康镜像及配置的固定计划回滚。

## 配置目标 Agent

先把受信任的 Windows Agent 绑定到资产。管理员在 Agent 服务安装目录的 `agent.json` 中，将以下对象加入顶层 `windowsContainerUnits` 数组，再重启该 Agent 服务。保留配置中已有的身份、资产绑定和访问控制。Docker CLI 和配置目录须为本机管理员维护的本地绝对路径，Agent 账号须可访问本地 Docker 命名管道。请使用专用网关和专用测试仓库验证。

```json
{
  "scope": {
    "projectId": "项目 UUID",
    "unitId": "部署单元 UUID",
    "repository": "registry.example.org/team/catalog",
    "hostPort": 18080,
    "allowData": true
  },
  "dockerBinary": "C:\\Program Files\\Docker\\docker.exe",
  "dockerConfig": "C:\\ProgramData\\NextTerminal\\DockerConfig"
}
```

宿主端口由管理员在目标机分配。无需公开端口时省略 `hostPort` 和下文的 `containerPort`。允许数据卷时可由制品声明 `data: true`，卷按单元命名，校验项目、资产和单元标签，挂载到容器的 `C:\data`。不同版本复用该卷，软件版本回滚保留卷内数据。

## 制品与操作

在 ZIP 根目录仅放 `windows-container.json`。镜像须使用单个平台的仓库摘要，已存在于目标 Windows 引擎，并包含能反映应用就绪状态的 Docker HEALTHCHECK。公开配置可放入 `environment`。此清单随项目制品及版本留存，适合普通配置值；敏感配置请由应用在运行时从授权的凭据存储读取。

```json
{
  "format": "nt-windows-container-v1",
  "image": "registry.example.org/team/catalog@sha256:替换为64位镜像摘要",
  "isolation": "process",
  "containerPort": 8080,
  "data": true,
  "environment": {"APP_ENV": "test"}
}
```

1. 上传 Windows/amd64 制品，关联单元、目标资产和版本，创建固定计划。需要审批的环境先申请并完成审批。
2. 在计划详情的「Windows 容器」选择资产，点击「检查兼容性」。结果显示主机构建号和镜像系统版本。检查通过后点击「发布容器」。
3. Agent 先创建候选容器，再停止当前服务并启动候选版本。候选版本健康后完成发布。若健康检查失败，Agent 清理候选并尝试恢复上一服务，记录恢复结果。
4. 若 Agent 断线，结果会进入「待恢复」。使用原计划的「继续原操作」核对容器状态并完成操作。长时间运行的记录在原执行时限结束后可恢复。保持同一 Agent、资产和本机授权。
5. 主动回滚时，为上一健康版本选择或创建包含相同镜像和配置的固定计划，完成该计划的审批后点击「回滚至此版本」。Agent 核对既有容器的归属和发布记录后重新启用该版本。旧版本由 Docker 保留供回滚和排障。操作员清理历史容器前应保留当前及上一健康版本。

## 支持矩阵

Hyper-V 隔离预检会通过 Windows 服务控制管理器确认虚拟机管理服务（vmms）与主机计算服务（vmcompute）均在运行。进程隔离使用对应的系统构建号规则。

当前执行器支持本机 Windows x64 的 Windows Docker 引擎与 Windows/amd64 镜像。服务端核对固定 ZIP 摘要和授权仓库，Agent 核对实际镜像摘要、系统版本、体系结构及健康检查。表中的组合表示执行器允许尝试的范围，实际主机还需安装对应 Windows 容器与 Hyper-V 组件。

| 主机 | 进程隔离镜像 | Hyper-V 隔离镜像 |
| --- | --- | --- |
| Server 2019，17763 | 2019 | 2019 |
| Server 2022，20348 | 2022 | 2019、2022 |
| Server 2025，26100 | 2022、2025 | 2019、2022、2025 |
| Windows 11，22000 至 26099 | 2022 | 2019、2022 |
| Windows 11，26100 及以后 | 2022、2025 | 2019、2022、2025 |

版本兼容规则依据微软公布的主机与基础镜像配对。[微软 Windows 容器版本兼容性](https://learn.microsoft.com/en-us/virtualization/windowscontainers/deploy-containers/version-compatibility)

## 在专用 Windows 容器主机复测

使用包含 Go 的开发机或已安装 Go 的专用测试主机。在测试仓库构建并推送健康样例，记录镜像摘要，再在测试机拉取该摘要。示例镜像从受信任的、与主机兼容的 Server Core 基础镜像构建。[测试镜像 Dockerfile](../../../backend/fixtures/project-release/windows-container/Dockerfile)

在仓库 `backend` 目录设置以下环境变量，执行原生回归。测试使用随机单元和容器名，依次验证兼容性、两次发布和一次回滚，并清理本次创建的容器。

```powershell
$env:NT_TEST_WINDOWS_CONTAINER_IMAGE = 'registry.example.org/team/catalog@sha256:替换为摘要'
$env:NT_TEST_WINDOWS_DOCKER_BINARY = 'C:\Program Files\Docker\docker.exe'
$env:NT_TEST_WINDOWS_CONTAINER_ISOLATION = 'process'
go test -v ./internal/agent -run '^TestNativeWindowsContainerLifecycle$' -count=1
```

### 用两个版本核对真实 HTTP 响应

准备一台独立的 Windows x64 容器主机或虚拟机。例如 Windows Server 2022（20348）配 Server Core LTSC 2022，可使用进程隔离。主机本地 Docker 命名管道需要能报告 `windows/amd64`；测试账号需要能创建、启动和删除测试容器。为同一测试仓库准备两个单平台镜像摘要，并分配一个专用空闲 TCP 端口，让测试程序通过主机回环地址读取服务。

两个镜像都使用本仓库的 [Dockerfile 和 HTTP 样例](../../../backend/fixtures/project-release/windows-container/)。构建上下文为该目录，`BASE_IMAGE` 指定兼容的 Server Core 镜像，`FIXTURE_VERSION` 分别取 `v1`、`v2`。将同一测试仓库中这两个镜像的摘要预先拉取至目标引擎。在专用 Windows 主机的 `backend` 目录执行以下命令，端口替换为分配值。

```powershell
$env:NT_TEST_WINDOWS_DOCKER_BINARY = (Get-Command docker.exe).Source
$env:NT_TEST_WINDOWS_CONTAINER_IMAGE = 'registry.example.org/team/catalog@sha256:替换为v1摘要'
$env:NT_TEST_WINDOWS_CONTAINER_IMAGE_V2 = 'registry.example.org/team/catalog@sha256:替换为v2摘要'
$env:NT_TEST_WINDOWS_CONTAINER_HOST_PORT = '18080'
$env:NT_TEST_WINDOWS_CONTAINER_ISOLATION = 'process'
& .\fixtures\project-release\windows-container\Verify-HttpLifecycle.ps1
```

测试先核对两个镜像的兼容性，再执行首次发布、升级、回滚。每步都从主机向已发布的端口请求 `/version`。验收脚本检查具名测试通过，并从日志中核对同一端口依次收到 HTTP 200 和精确正文 `v1`、`v2`、`v1`；测试跳过或缺少任一响应均会失败。完整日志会保存在运行目录，包含主机及镜像构建号、隔离方式、镜像摘要与候选容器的发布 ID。已预编译 Windows amd64 的 `internal/agent` 测试程序时，可传入 `-TestExecutable 'C:\试点\agent.test.exe'`，目标机无需安装 Go。

2026-11-28 开发环境运行 Linux Docker 引擎。主机兼容矩阵和执行分支通过隔离测试覆盖。原生结果按实际完成上述测试的主机和镜像组合记录。
