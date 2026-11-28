# PDR-05 Linux Agent 文件发布

日期：2026-11-19。分支 dev。schema 130，能力版本 109。

## 已接入的用户流程

项目配置 → Linux/files 部署单元 → 固定 ZIP 制品与版本组合 → 目标资产 → 不可变计划 → 按环境策略审批 → 创建并发布 → 查看运行状态、事件与版本序号。

控制端、TLS Agent 通道和实际文件切换已贯通。能力为 `projects.files-deploy / linux-private-directory-agent-v1`。`projects.deploy` 的通用跨平台执行能力仍不开放。

运行 API：

- `GET/POST /api/projects/{id}/plans/{planId}/file-runs`
- `GET /api/projects/{id}/file-runs/{runId}`
- `POST /api/projects/{id}/file-runs/{runId}/start`
- `POST /api/projects/{id}/file-runs/{runId}/cancel`
- `POST /api/projects/{id}/file-runs/{runId}/reconcile`

最后三个接口请求体为空对象；浏览器不能提交执行命令、远端路径、租约、回执或“强制成功”标记。历史和详情按当前资产权限隐藏资产及结果信息。

## 本地明确授权

现有只读探测绑定不会获得写权限。管理员需在 Linux Agent 的既有私有配置中设置 `probeAssetId`，并增加项目及部署单元的白名单：

~~~json
{
  "fileUnits": [
    {
      "projectId": "<项目 UUID>",
      "unitId": "<部署单元 UUID>",
      "root": "/srv/next-terminal/project-files/demo"
    }
  ]
}
~~~

以上仅展示待合并字段；保留已有连接和设备身份字段。`root` 必须与计划中的发布目录完全一致，父目录预先存在，叶目录为空、属于 Agent 系统账号且权限为 0700。用同一系统账号运行：

~~~sh
nt-agent -config /path/to/private-agent.json -init-file-units
~~~

初始化命令只在本地运行，不连接控制端。它不会接管非空目录、符号链接或其他项目目录；中断初始化需先检查残留，不能强行覆盖。然后按原有方式启动 Agent。启动时核验已初始化目录；每台 Agent 最多配置 16 个互不嵌套的根目录。

成功后通过 `<root>/current/` 访问制品。该链接原子切换到受验证的版本 payload；目录只供 Agent 同一系统账号读取。此模式适用于文件交付，不自动启动进程、改变 ACL、替换变量、准备运行时或执行脚本；面向其他服务账号的发布由独立服务适配器负责。

## 执行与恢复约束

- 服务端先提交 queued/running、单资产占用和递增租约，再传输固定摘要 ZIP。重复创建使用幂等键；已开始的运行不能重启。
- 创建、开始、传输等待及成功入库都复查当前权限。审批绑定计划摘要、申请人和项目版本；生产环境必须审批，申请人不能自批。
- Agent 白名单、项目/单元/资产/设备身份、目录摘要、连接代次、请求摘要和文件版本 CAS 共同限制执行范围。
- Agent 持久化 admission → staged → activated，目录锁跨进程串行化。校验压缩包及实际 payload，文件选择与 current 链接一致才返回成功。
- 排队 15 分钟过期后取消；已提交运行超过 10 分钟、断线、撤权或请求取消后无法确认结果时记 unknown，保留冲突占用，禁止自动重跑。
- “核实已完成结果”使用独立短期只读请求。它核对最新持久化成功记录、版本选择、current 链接及全部文件内容；证据一致时在一个带审计的事务中确认成功并更新实例版本。旧执行租约过期不妨碍读取历史证据。
- 核实要求当前环境 operate 和资产权限，不借用历史 deploy 审批；不重新部署，也不伪造执行时间。Agent 只有部分记录、文件损坏、链接改变、记录缺失或控制端恢复隔离时继续保留占用。
- 过期扫描使用游标，每页最多 25 条、每条独立事务，跳过已锁行。单条审计失败不回滚其他运行，后续扫描会再次处理。
- 离线备份恢复后，所有文件实例进入隔离；queued 取消，running 转 unknown。不会把备份中的历史状态直接当作远端实际状态。

资源界限：ZIP 32 MiB，解压总量和条目数沿用制品校验；控制端和每台 Agent 同时最多两个文件执行；每项目最多 1000 条运行，每个本地实例最多 128 次成功执行。达到上限明确拒绝，尚不自动删除历史。

## 可重复验收

启动既有 Docker 实验环境后运行：

~~~sh
python scripts/project-release/verify-files.py
~~~

脚本使用已缓存的摘要固定 Go 镜像、既有隔离 PostgreSQL 网络和随机测试 schema；源码只读挂载，无 Docker socket。实验凭据仅从本地安全文件注入环境，输出再次脱敏。证据写入 `.local/pdr/phase1-lab/file-execution-checks/verification.json` 及分项日志。

验收覆盖真实 API、PostgreSQL、TLS/WebSocket/Yamux、Agent 和文件系统，包含首次发布/升级、重复请求、跨单元拒绝、重连历史回执、审批撤权、取消、审计故障、失去回执后的核实、资产占用、过期处理、锁跳过及恢复隔离。文件执行另有 admission、staged、selected、activated 四个检查点的独立进程 SIGKILL 测试。

## 尚未交付

部分执行的修复/回退、缺失记录的安全解除占用、恢复实例的重新对齐、自动版本保留、完整 systemd/Compose 远端运行、Windows 服务/IIS 端到端、来源构建、模板/AI 和通知仍需完成。上述文件验收不等同于第一期整体验收，也不证明 Windows 原生支持。
