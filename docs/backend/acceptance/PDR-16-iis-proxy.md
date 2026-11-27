# PDR-16　IIS 反向代理

在 Windows 部署单元选择「IIS 反向代理」。Node.js、Python 和 Go 的模板均将后端进程交给独立的服务单元管理。先发布后端，使其监听本机 HTTP 端口，再发布 IIS 站点。需要按顺序发布两个组件时，在分批发布中将服务计划设为前驱。

1. 在目标机安装 IIS URL Rewrite 和 Application Request Routing，并由主机管理员启用 ARR 的代理设置。此开关影响整台主机。[Microsoft IIS 反向代理说明](https://learn.microsoft.com/en-us/iis/extensions/url-rewrite-module/reverse-proxy-with-url-rewrite-v2-and-application-request-routing)
2. 在 Agent 的 IIS 登记中指定 `mode` 为 `iis-proxy`，并在 `site.upstreamPort` 填写后端实际监听的端口。发布目录、站点、池和绑定仍按[一期 IIS 登记流程](PDR-07-iis-windows11-pilot.md)设置。上游端口范围为 1024–65535，须与站点绑定端口不同。
3. 在部署单元的「运行配置」中填写相同上游端口和绑定，保存后下载站点配置 ZIP，将其作为该单元的制品上传。每个包只含一个固定的 `web.config`。Agent 在写入发布记录前核对其内容和本机上游端口。
4. 在计划中配置经过站点绑定的 HTTP 健康检查，选择资产执行。升级触发健康检查失败时，Agent 按已登记的历史站点定义恢复，重新检查上一版本的健康状态。运行历史保留实际回执。

控制面和 Agent 使用同一份定义计算摘要。旧静态与 ASP.NET 站点省略上游字段后继续使用原摘要。代理目标固定为 HTTP 回环地址，站点传递请求路径和查询参数。

## `work` 原生试点结果

2026-11-25，`TestIISPilot/iis-proxy` 在 `work` 的 Windows 11 x64（build 26300）上通过，耗时 77.81 秒。运行编号为 `afdc8e29-0c6f-4bcd-8b12-1a5f9f1e193b`。本次使用独立站点、应用池和固定回环后端。Node.js、Python、Go 三种模板由自动化测试覆盖。

| 修订 | 实际回执和 IIS 状态 |
| --- | --- |
| 1，首版健康失败 | `health_failed_removed`。站点和应用池均已停止，物理路径指回 `bootstrap`。 |
| 2，发布成功 | 站点和池启动，物理路径指向本次发布目录。IIS 转发路径与查询参数，响应为 HTTP 200。 |
| 3，升级成功 | 站点切换到新的发布目录，转发检查再次返回 HTTP 200。 |
| 4，升级健康失败 | `health_failed_rolled_back`。站点和池均运行，活动目录与修订 3 完全相同，查询参数经 IIS 转发后返回 HTTP 200。 |
| 5，再次发布 | 站点切换到本次发布目录，转发返回 HTTP 200。 |

试点前主机缺少 URL Rewrite 和 ARR。本次安装两份已验签的微软 x64 MSI，启用 ARR 代理。结束后卸载两项产品、移除临时代理设置。两个安装和两个卸载进程的退出码均为 0。现场核对了站点、应用池和运行中站点清单，三者均与试点前一致。两个模块、试点站点和池、任务及暂存目录已清除。

## 重复演练

在 `work` 上通过已授权的 RDP 共享盘传入试点程序，核对 SHA-256 后，在该机的 LocalSystem 会话中运行以下 PowerShell 命令。`NT_PDR_IIS_PILOT` 要填写目标 Windows 的实际计算机名。

```powershell
$env:NT_PDR_IIS_PILOT = $env:COMPUTERNAME
$env:NT_PDR_IIS_PROXY = '1'
& .\iis-proxy.test.exe '-test.run=^TestIISPilot$/^iis-proxy$' '-test.v'
```

演练读取 IIS 的活动物理路径，核对首版失败后站点和池已停止、升级后指向该修订的目录、失败升级后指回上次成功的目录。回退后再次通过 IIS 请求回环后端，检查 HTTP 状态和查询参数。

保存包含 `PASS: TestIISPilot/iis-proxy`、五次修订回执及本轮站点、池和目录名称的完整日志。顶层测试在缺少试点标志时会跳过，因此只看进程退出码不足以判定通过。演练结束后按日志清理本轮创建的资源。
