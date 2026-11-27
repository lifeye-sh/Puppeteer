# PDR-13 任务调度归属与时间预览

在「项目与发布中心 → 部署单元 → 运行配置」中，Linux 和 Windows 的「一次性或定时任务」单元可选择一个调度来源。编辑需要当前环境的配置权限和最新单元版本。

| 调度归属 | 保存的内容 | 可做的核对 |
|---|---|---|
| 手动 | 清除调度规则，保留已有成功条件 | 查看退出码和必需结果文件 |
| 操作系统调度 | 记录由目标操作系统负责触发 | 在计划中核对归属 |
| 平台调度 | 五段 cron、IANA 时区、漏跑策略和重叠策略 | 在保存前点击「预览时间」，核对未来五次预计时间。保存后可在运行配置中重新查看 |

例如，`0 9 * * 1-5` 配合 `Asia/Shanghai` 表示北京时间周一至周五 09:00。后端按 UTC 返回每次预计时刻，页面按选定时区显示。夏令时切换会跳过当地不存在的时刻，重复的当地时刻对应不同的 UTC 时间。[时区与夏令时测试](../../../backend/internal/modules/automation/schedules_test.go)

平台漏跑策略可选「跳过错过的运行」或「合并补执行一次」，重叠时的策略为跳过本次触发。当前交付支持保存和预览。任务派发、目标机系统调度注册、实际补跑和并发裁决仍待接入。

## API 与计划

- `POST /api/projects/{id}/units/{unitId}/runtime/task-schedule-preview` 接收拟议的平台调度规则，返回从请求时刻起的五个 UTC 时刻。预览保留当前配置和单元版本。
- `PUT /api/projects/{id}/units/{unitId}/runtime` 通过 `config.taskSchedule` 保存规则。系统调度传 `{"owner":"system"}`。切回手动时省略该字段并传 `clearTaskSchedule: true`。旧客户端省略这两项时保留已存规则。
- `GET /api/projects/{id}/units/{unitId}/runtime` 为已保存的平台规则返回 `taskScheduleNext`。项目查看者可以读取已存预览。预览拟议规则和保存配置均需要配置权限。
- 发布计划固定创建时的调度归属和策略。修改单元后，旧计划显示配置已变更，仍可核对原始规则。随时间变化的五个预览时刻只出现在运行配置响应中。[运行配置接口](../../../backend/internal/application/project_runtime.go) · [计划与权限测试](../../../backend/internal/application/project_task_schedule_test.go)

平台规则请求示例

```json
{
  "owner": "platform",
  "cron": "0 9 * * 1-5",
  "timezone": "Asia/Shanghai",
  "misfire": "fire_once",
  "overlap": "skip"
}
```

## 验收记录

- 真实 PostgreSQL 和项目 HTTP API 验证了配置权限、过期版本冲突、旧客户端保留规则、切回手动、预览无写入，以及单元变更后的计划摘要。发布中心停用测试同时核对了调度能力标记。[专项测试](../../../backend/internal/application/project_task_schedule_test.go)
- Go 单元测试覆盖 Linux、Windows、无效时区、无效日期、夏令时切换，以及跨世纪的闰日时间表。[时间预览测试](../../../backend/internal/modules/projectrelease/task_schedule_test.go)
- Edge 打开实际运行配置和计划详情组件，使用模拟 HTTP 服务核对保存前后五个时间、时区显示、错误提示、过期预览响应、切换归属及旧后端兼容。接口请求记录和计划页面快照位于本地 `.local/pdr/phase2-schedule-ui/`。前端通过 TypeScript 检查和 backend 模式构建。
- 发布中心回归通过 93 个项目用例，10 个需要专用上游、原生环境或长时间运行的用例按条件跳过。本地汇总为 `.local/pdr/phase2-task-schedules/regression/verification.json`。
