# Kubernetes 双集群工作节点验证

2026 年 11 月 29 日，候选 `382e6909` 在两套 Kubernetes v1.34.0 集群上通过验证。east 和 west 的工作节点都从临时仓库拉取了镜像。west 因缺少更新权限首次发布失败，只重试 west 后，east 的 Pod UID、Deployment 代际和修订号均保持原值。两个目标回滚后均进入 `restored`，分别通过 HTTP 返回 `v1`。运行从北京时间 01:30 至 01:39，测试容器、网络及临时凭据已清理。[完整运行记录](PDR-21-workers.json)

从项目根目录运行以下命令。测试需要 Linux AMD64 Docker、kind v0.30.0、kubectl、Python 3 和已下载的后端 Go 模块缓存。Docker 必须能够启动 kind 的节点容器。节点内通过独立的 containerd 运行 Kubernetes 工作负载。

```shell
python scripts/project-release/verify-kubernetes-workers.py --kind kind --kubectl kubectl
```

要验证另一个工作区的候选版本，追加 `--source <候选仓库目录>`。脚本只向测试容器挂载两份验收测试文件，业务代码从候选目录只读加载。报告会记录该候选的 Git 提交。

测试固定 Kubernetes 节点镜像为 `kindest/node:v1.34.0@sha256:7416a61b42b1662ca6ca89f02028ac133a309a2a30ba309614e8ec94d976dc5a`。测试镜像仓库使用 Distribution 2.8.3。运行前将脚本列出的节点、镜像仓库、Go 和 PostgreSQL 镜像拉取到本机。可通过 `--go-image`、`--registry-image`、`--postgres-image` 使用本机已有的等效镜像。使用 `--go-modules` 指定已填充的 Go 模块卷，`--go-cache` 可复用 Go 编译缓存。

每次运行创建独立 Docker 网络、镜像仓库和 PostgreSQL，在 east 和 west 两个临时集群中各创建一个控制面节点和一个专用工作节点。测试网桥默认使用 `10.253.241.0/26`，启动前检查主机路由和 Docker 网段。发生重叠时可通过 `--subnet` 指定空闲的 10.x 子网。脚本会为每个集群生成独立的临时 kubeconfig。发布后端只持有对应命名空间内 `web` Deployment 的服务账户令牌。

| 阶段 | 检查 |
| --- | --- |
| 准备 | 将两个固定摘要的 HTTP 服务镜像推送至临时 OCI 仓库。在两个 worker 检查 v1 Pod 就绪、成功拉取事件和真实 HTTP 响应。 |
| 发布 | 通过项目、组件、部署单元、制品、版本和计划的正常接口创建同一份冻结计划。在 east 发布 v2，检查计划目标就绪。 |
| 部分失败 | west 的服务账户只持有读取权限，发布请求得到 403。检查持久化失败、east 的 v2 响应以及 west 原有 v1 Pod。 |
| 仅重试 west | 恢复 west 对指定 Deployment 的 patch 权限，单独重试 west。检查两个 worker 均返回 v2，且 east 的 Pod UID、Deployment UID、代际及修订号相同。 |
| 回滚 | 分别通过计划的恢复操作还原原始镜像摘要。检查两个目标进入 restored，两个工作节点分别返回 v1。 |

每次运行将 `verification.json` 和发布中心测试的 `release.log` 留在 `.local/pdr/phase3/kubernetes-workers/<运行编号>/`。报告含镜像摘要、计划路径、每次观测的 Pod UID、调度节点、镜像 ID、Kubernetes 拉取事件、版本响应和时间。所有集群操作均使用本轮生成的临时 kubeconfig，该文件和服务账户令牌在测试结束时清理。

[固定版本的 kind 发布说明](https://github.com/kubernetes-sigs/kind/releases/tag/v0.30.0) · [kind 本地镜像仓库配置](https://kind.sigs.k8s.io/docs/user/local-registry/)
