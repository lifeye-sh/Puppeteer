# PDR-13 Linux 本地任务执行与结果归档

在「项目与发布中心 → 部署单元 → 发布计划」打开任务的计划详情，点击「下载本地任务定义」。该入口面向测试或预发布环境中由目标机手动或系统调度启动的 Linux 程序。程序及其依赖应已安装在目标机，运行账号须能使用计划中固定的工作目录。

## 从计划到本地运行

1. 为任务设置程序绝对路径、参数、工作目录、运行超时、成功退出码及必需结果文件，随后创建发布计划。
2. 下载时，控制面核对当前配置和部署权限、资产可见性及冻结快照。本次支持的计划使用本机已有程序，环境无需平台变量、项目密钥或独立审批。定义文件记录计划 ID、快照摘要、平台、程序、参数及结果条件。
3. 使用目标机上的普通任务账号进入计划工作目录。运行器要求该目录由本账号持有且权限为 `0700`。核对程序和参数后在命令行显式传入，输出 ZIP 选择工作目录之外的新文件。程序接收独立参数和空环境。

以下示例对应验收用报表程序。目标机已安装 Python，工作目录中已有 `report.py`，归档目录对任务账号可写。

```sh
cd /tmp/nt-task-work
nt-task-run -definition /srv/task-definitions/weekly.json -out /srv/task-results/weekly-001.zip -- /usr/local/bin/python3 report.py 'weekly report'
```

运行器支持原生 Linux ELF 程序。脚本需要如示例一样显式使用解释器。可从仓库的 `backend` 目录构建运行器。[运行器源码](../../../backend/cmd/nt-task-run/main.go)

```sh
go build -o nt-task-run ./cmd/nt-task-run
```

## 如何读取结果

| ZIP 条目 | 内容 |
|---|---|
| `receipt.json` | 计划 ID、快照摘要、所用定义文件的 SHA-256、本次运行 ID、时间、状态、退出码、输出字节数、结果文件清单及 SHA-256 |
| `stdout.log`、`stderr.log` | 两路独立输出，各保留最初 64 KiB，超出时在回执中标记截断 |
| `results/<相对路径>` | 本次新建或更新的必需结果文件，最多 32 个、单个 4 MiB、合计 16 MiB |

程序正常退出、退出码符合计划、全部必需文件均有本次写入证据时，状态为 `succeeded`。原样遗留的报表列入 `stale`，缺少的报表列入 `missing`。运行器按文件身份、时间及内容摘要核对变化。结果路径需使用一致的目录大小写，支持的 Linux 文件系统需提供 `openat2` 和 `/proc/self/fd`。符号链接、硬链接、设备、跨挂载路径及采集中发生变化的文件会导致采集失败。采集失败时，归档保留回执和日志。

命令退出状态 `0` 表示任务满足成功条件，`1` 表示已生成失败、超时、取消或待核对的回执，`2` 表示调用或归档发布错误。运行超时时，运行器终止自己启动的进程组并回收进程。该生命周期适用于前台程序。

同一工作目录中的本地运行采用排他锁。归档创建前预留 `.pending` 文件，完整写入并同步后才发布最终 ZIP。相同归档名的再次调用会在启动程序前停止，适合系统调度器为同一次触发复用固定的归档名。出现 `.pending` 或归档错误时，应核对任务副作用及已有 ZIP，再决定是否另行执行。

结果保存在执行机，回执的 `source` 为 `local-process`。快照摘要用于关联计划。Agent 证明、已安装程序的制品摘要核对、向控制面回传结果及生产审批属于后续执行链路。

## 验收

Linux amd64 使用普通账号运行真实 Python 程序。程序返回允许的退出码 3，输出 90000 字节标准输出和 16 字节标准错误，归档包含 27 字节的 `reports/summary.json`。验收覆盖命令及工作目录不匹配、文件覆盖与陈旧、缺失和异常文件、非预期退出码、超时、并发，以及已有归档和中断预留文件。Linux arm64 已交叉编译。[验收入口](../../../scripts/project-release/verify-local-tasks.py) · [实际进程场景](../../../backend/fixtures/project-release/local-task-acceptance.py)

2026-11-25 的隔离验收从真实 PostgreSQL 项目创建测试计划，经 `GET /api/projects/{id}/plans/{planId}/local-task-definition` 下载文件。计划 ID 为 `2874c219-846a-4467-a870-f913bbbec009`，快照 SHA-256 为 `76addb09ad48a2169fd96f64a6f0a02be18e0e6710d13b6487513c97e84a7c95`。另用 Edge 的真实计划详情组件配合模拟 HTTP 检查了允许的下载，以及点击时撤权、返回不同计划 ID 或快照摘要时终止下载。[导出路由](../../../backend/internal/application/project_local_task_export.go) · [PostgreSQL 验收](../../../backend/internal/application/project_local_task_export_test.go)

复验可从仓库根目录运行 `python scripts/project-release/verify-local-tasks.py`。已有相同验收计划导出的 JSON 时，可用 `--definition <文件>` 传入原文件。脚本在独立 Docker 容器构建和运行，报告、两个 Linux 架构的运行器、校验和及示例 ZIP 写入新的本地证据目录。
