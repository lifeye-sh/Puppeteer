# 蓝绿切换与按请求比例灰度

一个路由器承接一个应用的 HTTP 入口。蓝端运行当前稳定版本，绿端运行固定计划中的候选版本。两端分别位于同一部署单元的两项资产上。路由器实际转发业务请求，每 100 个请求按设置的比例分配。长连接在建立时选择上游，已经建立的连接继续使用原上游。

## 准备固定的两端

1. 用发布中心部署蓝端稳定版本与绿端候选版本，保留两个当前安装修订的成功回执。支持的回执来自 Linux 文件分发、Compose、systemd、Windows 服务或 IIS。取出候选计划、项目、蓝绿资产的 ID，以及候选计划的快照 SHA-256。运行中的部署、已隔离的实例或与当前修订不符的回执会关闭切流入口。
2. 在两个应用的就绪地址返回 HTTP 2xx 和 `X-NT-Release-Artifact` 响应头。响应头值为各自实际运行制品的 64 位小写 SHA-256。路由器每轮直接检查两个地址。
3. 为此入口生成独立的 UUID 和随机凭据。下例在受管理员保护的 Shell 中为路由器进程设置凭据，并输出可交给发布中心的摘要。

```sh
export NT_TRAFFIC_TOKEN="$(openssl rand -hex 32)"
printf %s "$NT_TRAFFIC_TOKEN" | openssl dgst -sha256
```

## 配置发布中心

将路由表保存到管理服务可读的文件，在管理服务设置 `NT_RELEASE_TRAFFIC_ROUTES_FILE` 指向该文件。容器使用只读挂载。替换下例中的资产、计划、路由和摘要值。每个路由使用独立的凭据。

```json
[{
  "id": "<路由 UUID>",
  "projectId": "<项目 UUID>",
  "planId": "<候选计划 UUID>",
  "snapshotSha256": "<候选计划快照摘要>",
  "blueAssetId": "<稳定资产 UUID>",
  "greenAssetId": "<候选资产 UUID>",
  "tokenSha256": "<路由器凭据的 SHA-256>",
  "policy": {
    "minRequests": 20,
    "maxErrorPercent": 2,
    "maxLatencyMs": 1000,
    "observeSeconds": 30
  }
}]
```

项目成员只能在已有路由上操作。配置文件内的资产、计划和阈值与本次切流绑定。进入另一计划或修改绑定时，为新配置分配新路由 ID。凭据轮换时可保留路由 ID，协调替换路由器的凭据及发布中心的摘要。

## 启动路由器

候选后端镜像内提供 `/app/nt-release-traffic`，可用同一镜像另起入口容器并指定这个程序作为启动命令。也可以在源码的 `backend` 目录构建 `go build -o nt-release-traffic ./cmd/nt-release-traffic` 后交给入口节点。通过受保护的环境变量传入 `NT_TRAFFIC_TOKEN`，再在入口节点保存以下配置。两端使用独立的 HTTP 或 HTTPS 源站。使用 HTTPS 时，由系统信任存储验证服务器证书。

```json
{
  "controlUrl": "https://release.example.org",
  "listen": "127.0.0.1:9000",
  "routeId": "<路由 UUID>",
  "snapshotSha256": "<候选计划快照摘要>",
  "blueAssetId": "<稳定资产 UUID>",
  "greenAssetId": "<候选资产 UUID>",
  "blue": {"url":"http://stable.internal:8080","healthPath":"/ready","artifactSha256":"<实际稳定制品摘要>"},
  "green": {"url":"http://candidate.internal:8080","healthPath":"/ready","artifactSha256":"<实际候选制品摘要>"}
}
```

运行 `./nt-release-traffic router.json`，把现有业务前置代理的上游指向这个监听端口。对外 HTTPS 可沿用该前置代理。控制地址应为管理服务已允许访问的同源地址。路由器启动时把流量发送到蓝端。一个路由 ID 同时允许一个活跃路由器实例。

## 逐步切流或直接切换

在候选计划详情的「流量发布」查看两端的探测、安装回执和当前实际绿端比例。受保护环境由当前申请人使用有效审批操作。初始观察通过后可先切 5% 或 25%，也可直接切 100% 进行蓝绿切换。每次增加比例后，等待路由器确认实际比例和观察时间达标再继续。在 100% 观察达标后点「完成切换」。

指标以当前流量比例下最近一分钟的绿端业务请求计数。探测流量单独统计。错误包括连接失败和上游 HTTP 5xx，耗时是发起上游请求到收到响应头的时间。流量太少时，页面保留当前阶段。绿端探测失败、达到最少样本量后的错误率或最长耗时超限、部署回执失效时，服务端要求恢复蓝端。失去控制面租约达到 15 秒时，路由器自行恢复蓝端。恢复控制连接后再次增加流量需由操作员发起。

操作员也可以直接点「恢复蓝端」。页面分别显示目标比例与路由器最近一次确认的比例。展开「流量变更记录」查看各次切换以及自动恢复原因。业务入口属于原服务的可用性边界，应持续维护蓝端作为恢复目标。

## 独立回归

`go test ./internal/platform/projecttraffic` 使用两个 HTTP 服务实测比例分配、蓝绿切换、指标和租约过期。`NT_TEST_DATABASE_URL` 指向专用测试数据库时，运行 `go test ./internal/application -run TestProjectTrafficWeightedFlowAndRollback -count=1` 可通过真实 Agent 在两项目标上部署不同版本，再经已鉴权的发布计划接口和实际路由器演练切流与自动恢复。
