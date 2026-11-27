# PDR-00 Docker 隔离实验环境

日期：2026-11-18。分支 dev。按用户“在 docker 环境模拟上述环境”的要求增加测试设施；没有变更生产 API、schema、能力版本及发布状态。

入口：[使用说明](../../../backend/fixtures/project-release/README.md)、[Compose](../../../backend/fixtures/project-release/compose.yaml)、[启动器](../../../scripts/project-release/lab.py)、[验证脚本](../../../backend/fixtures/project-release/smoke.py)。

## 实测

当前 Docker 引擎为 Linux。实验项目 `nt-pdr-phase1-lab` 已启动，验证命令：

```powershell
python scripts/project-release/lab.py up
python scripts/project-release/lab.py check
python scripts/project-release/lab.py status
```

容器内测试已通过 11 组检查，并通过 Windows 模拟器重启后的独立持久化检查：

- 模拟标签和无效凭据拒绝。
- Python、Node.js、Go 三个真实 Linux 进程的健康响应。
- SCM、IIS、systemd、Compose 四类状态模拟：首次发布、升级、回滚、资源归属、过期修订、同 ID 重放和请求冲突、文件占用/权限/超时/健康失败、响应丢失后的回执查询、停止后删除；IIS 额外检查绑定冲突。
- 固定 GitHub 元数据/ZIP、Jenkins 模拟队列与下载摘要。
- 官方 Jenkins 容器真实登录、CSRF、构建、归档和下载；与 GitHub 模拟 ZIP 的 SHA-256 一致：`fa86fdbbaae8ec11d562cb2fa9401b0c25ebfee478847b58382408599ba7b0cc`。首次完整通过为构建 #2，后续复验构建号以本地报告为准。
- 持久化 sentinel 资源和请求回执在模拟器容器重启后仍存在，修订保持 1。

启动器另验证全部 HTTP 地址可从宿主机访问、公开端口均绑定回环地址，以及 PostgreSQL 内部 SQL 查询。最新结果与时间保存到 `.local/pdr/phase1-lab/verification.json`，不含凭据；地址保存到相邻 `endpoints.json`，不固定端口。

## 验收边界

此记录验证实验设施，不验证 Next Terminal 生产部署链路。Jenkins 真实构建从模拟 GitHub 下载固定制品，未接入平台连接器；语言样例由 Compose 启动，未由项目发布执行器安装。数据库当前为空实验库，未跑平台迁移或备份恢复。

SCM/IIS/systemd/Compose 的动作只修改隔离状态文件。模拟器中的项目归属是测试标签，不代表平台成员权限已验收。原生文件锁、Windows 服务身份、ACL、SCM 注册、IIS 配置、Linux systemd 管理和主机重启仍需相应平台实测。容器重启证明模拟记录保留，不能代替主机故障、断电或服务自动恢复验收。

未打开 Windows Agent 公开启动入口，`projects.deploy` 仍未实现；一期整体不能因此标为完成。后续可使用本实验环境推进连接器、计划执行状态和失败恢复开发，再补对应真实执行器验收。
