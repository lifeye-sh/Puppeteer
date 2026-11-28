# Linux SSH 目标预检

2026-11-24。项目计划详情中的 **Linux SSH 预检** 接受已保存的计划摘要和该计划内的单个 SSH 资产。操作入口为 `POST /api/projects/{id}/plans/{planId}/preflight/ssh`，能力键为 `projects.ssh-preflight`。数据来自本次远端观察，界面显示观察时间。

操作人在已审查的机器上安装当前 Linux `nt-agent` 至 `/opt/puppeteer-agent/nt-agent`，可复用资产安装 Agent 的原有流程。仅执行预检时，助手以 SSH 凭证的用户身份工作，无需常驻 Agent 或 root。文件、systemd 和 Compose 的实际写入继续通过显式配置的受管 Agent、持久化运行和本地执行日志进行。

服务端先检查会话、项目权限、环境部署授权、计划快照、目标绑定、资产连接及命令策略，核对主机端口及已保存的主机公钥。使用资产配置的直接连接、Agent 网关、跳板、网关组或代理。在事务中记录审计和凭据使用。连接期间每 500 毫秒检查授权和固定版本，读取结果前再次核对。工作时限 20 秒，复用重任务并发额度。目标端时间须与控制面同步。

SSH exec 命令固定为 `/opt/puppeteer-agent/nt-agent --ssh-preflight`。路径等参数通过限长 JSON 标准输入传递。回执绑定随机查询 ID、完整请求 SHA-256 及观察时间。助手从 uname 获取实际内核架构，逐段打开目录且拒绝符号链接，通过文件系统和有效用户权限检查磁盘空间与目录写权限。检查项目还包括 systemd 运行目录与固定 Docker CLI 的存在性。空间门槛为压缩 ZIP 和展开文件大小之和。镜像、Docker daemon 的健康状态及安装依赖各自使用对应模式的发布预检。

实际验收使用 PostgreSQL、Linux/amd64 容器、真实 OpenSSH 守护进程、临时非 root 账号及重新编译的助手。计划目标得到主机架构、可写目录和磁盘读数；错误快照、计划外资产、未确认或已变化的主机密钥被拒绝。辅助测试核对目录缺失、符号链接、回执重放、时限、大小和目录只读行为。复验命令为 `python scripts/project-release/verify-linux-preflight.py`，依赖现有一期 PostgreSQL 实验环境及 `backend/fixtures/ssh` 的本地镜像。

独立 Debian 12 Hyper-V 虚拟机也通过了项目 API、临时 PostgreSQL 和真实 OpenSSH 的 `TestProjectSSHPreflight`（9.11 秒）。非 root 账号使用 `/opt/puppeteer-agent/nt-agent --ssh-preflight`，报告实际架构 amd64、可写目录、可用空间 6,226,034,688 字节，计划所需空间 2,240,120 字节。测试随后更换已保存的主机公钥并验证预检被拒绝。
