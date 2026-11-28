# systemd 应用数据持久化

日期：2026-11-19。功能在能力版本 120 引入；当前版本以系统能力接口为准。

部署配置增加可选 `systemd.persistentData`。启用后，服务使用 `/var/lib/nt-pdr-<unitId>-<serviceName>`，应用通过 `STATE_DIRECTORY` 获取目录。目录模式为 0700，由服务账户持有；应用制品仍然不可写。配置进入不可变计划及审批摘要，旧计划未启用此字段时保持原定义摘要。

Agent 单独声明 `project-systemd.state-directory.v1` 能力；控制面拒绝向不支持此功能的 Agent 下发。目标预检增加持久化目录检查，验证 systemd 244 以上、受信任父目录，以及已有目录的历史受管记录、UID/GID、权限和 ACL。首次发布遇到已有目录直接阻断，避免 systemd 接管并修改外部目录所有权。历史受管目录丢失时也阻断，防止静默创建空数据目录。启用后不允许用户覆盖 `STATE_DIRECTORY` 环境变量。

升级、回退与版本保留清理共享同一数据目录，禁用选项也不删除数据。回退只恢复程序和运行配置，不回退业务数据或数据库结构；应用需要自行保持版本间的数据兼容性。本功能不提供备份、配额或数据迁移。不同应用建议使用独立系统账户。

验证：`verify-servicejobs.py` 在隔离 systemd 容器中以非 root 服务账户写入计数文件，经历成功部署、失败候选、自动回退、再次升级、版本清理中断恢复和容器重启后检查数据连续性。`verify-services.py` 覆盖 API、TLS Agent、非受管目录阻断与发布回退后的数据保留；最终结果见对应实验报告，尚未通过的运行不得作为验收证据。

依据：[systemd.exec 的目录和环境变量定义](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)。
