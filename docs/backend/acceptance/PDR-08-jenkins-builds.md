# PDR-08 Jenkins 手动构建

日期：2026-11-19。schema 132，能力版本 111。该切片已实现 Jenkins 手动构建、队列与构建关联、只读状态核实、取消及日志。同一制品库也接收 GitHub 固定源码工作流的结果。[GitHub 真实验收](PDR-08-github-builds.md)

## 使用

管理员在 `NT_PROJECT_JENKINS_ENDPOINTS` 配置允许连接的地址。所有者建立固定 Jenkins 来源及项目密钥版本；凭据可使用 API token，使用密码时客户端获取会话绑定的 crumb，不关闭 Jenkins CSRF 保护。

Jenkins Freestyle/Pipeline 任务须声明字符串参数 `NT_RELEASE_REQUEST`。系统自动填入独立运行 UUID，其余参数采用任务默认值。参数必须保留在队列和构建元数据中，不要在流水线中删除。当前不接收任意构建参数、不创建或修改生产 Jenkins 任务，也不触发 Multibranch 扫描。

项目来源的“构建”打开历史，维护者点击“手动构建”。成功后“导入制品”预填具体构建编号，继续填写归档 ZIP 路径、可信摘要及目标平台。构建成功不会自动部署。

## 状态与权限

- 提交意图与审计同事务保存，然后最多发送一次构建 POST。同一项目/发起人/幂等键返回已有运行；不同来源或版本不能复用。
- 每来源至多一个未完成运行，每项目最多 1000 条历史。运行未知时保留占用，不通过删除或重新发送来猜测结果。
- 队列位置必须属于允许端点。读取时同时核对固定任务 URL、请求参数、队列 ID 和构建编号；远端 URL 仅作证据，不用于发起请求。
- POST 响应丢失后，通过队列及任务最近 100 条构建查找请求标识。找不到、出现重复关联或证据冲突时仍为 unknown；历史已清理可能无法自动找回。
- 后台只执行 GET 状态核实，单页 5 条、每条 2 秒、带游标。重启不会重新提交或取消构建。
- 取消先保存版本化取消意图及审计，再核对当前构建并发送取消。受理不等于已停止，以之后的 ABORTED/队列取消证据为准。允许显式再次请求，至少间隔 5 秒、最多 10 次，不自动重复。
- 当前账号、模块权限和项目成员在操作前后及等待中复查。查看者只能读构建状态历史；日志、远端核实和取消需要维护者。停用来源或归档项目阻止新构建，但允许当前维护者核实和取消既有工作。
- 恢复后所有构建记录隔离，活动记录变为 unknown，历史关联保留；不自动访问原 Jenkins。

## 日志

只读取固定且已核对的构建 `consoleText`，以纯文本展示。最多读取 1 MiB，超过时隐藏内容；小于此限制的日志对来源凭据及其 Basic/Base64、URL 编码形式脱敏后最多显示 64 KiB。日志不存数据库、不进入操作审计、响应禁止缓存。Jenkins 任务本身仍须通过凭据绑定和日志掩码保护构建系统掌握的其他秘密；本模块无法识别任意第三方秘密。

## 接口

- `GET/POST /api/projects/{id}/sources/{sourceId}/builds`：分页历史、持久化提交。
- `POST /api/projects/{id}/build-runs/{runId}/refresh`：只读核对远端状态。
- `POST /api/projects/{id}/build-runs/{runId}/cancel`：携带当前 version。
- `POST /api/projects/{id}/build-runs/{runId}/log`：读取当前构建日志。

不向浏览器暴露 Jenkins 凭据、crumb、cookie 或内部网络错误正文。

## 验证

执行 `python scripts/project-release/verify-builds.py`，证据保存在 `.local/pdr/phase1-lab/build-checks`。

已通过：会话 crumb、缺少关联参数、外部队列跳转、任务/队列/请求不匹配、队列消失后的构建找回、凭据脱敏；真实 PostgreSQL 的角色隔离、提交/取消审计失败无远端写入、幂等、未知占用、响应丢失恢复、状态版本冲突与恢复隔离。

真实隔离 Jenkins：`pdr-sample` 构建 4 经 API 提交、核实成功并导入归档制品；`pdr-cancellable` 构建 1 已从 running 经取消核实为 cancelled。该样例上游为实验服务。2026-11-24 复验中，`pdr-sample` 构建 5 成功导入，`pdr-cancellable` 构建 2 经取消后核实终态。独立 TLS Linux Agent 用例将 Jenkins 归档经发布计划切换至磁盘，并核实 `current/sample/index.html`。前端类型检查和生产构建通过。[来源与目标平台记录](PDR-08-fixed-source-imports.md)

Playwright 使用真实页面组件和模拟 API 核对了 unknown → 成功状态刷新、成功后的取消按钮禁用、纯文本日志，以及“导入制品”准确预填构建编号。截图位于 `output/playwright/pdr-build-import.png`。schema 132 全量迁移、完整和控制面 dump/restore、构建关联保留及活动来源唯一约束验证通过。日志访问审计只记录关联 ID，不保存正文。

协议依据：[Jenkins Remote Access API](https://www.jenkins.io/doc/book/using/remote-access-api/)、
[CSRF Protection](https://www.jenkins.io/doc/book/security/csrf-protection/)。
