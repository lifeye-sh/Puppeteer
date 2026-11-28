# Kubernetes 多集群发布

发布操作针对已有 Deployment 的一个应用容器。一次计划可覆盖多个集群或命名空间。每行目标独立发布、观察、恢复，适合先发布测试集群，再处理其他集群。

## 建立计划

1. 在项目内创建组件和环境，新增部署单元并选择「Kubernetes Deployment」。操作系统和架构选择工作负载实际使用的镜像平台。环境变量及探针由目标工作负载维护。
2. 为每个目标创建或选择一项代表该工作负载的资产，再在部署单元绑定这些资产。操作员需要这些资产的连接权限。复制项目、部署单元和各资产的 ID，用于下面的运维授权和目标清单。
3. 将下例保存为 `kubernetes-release.json`，替换为实际资产 ID 及镜像仓库返回的不可变摘要。多个集群时在 `targets` 数组增加对应的行，每项已绑定资产出现一次。将此文件直接打成 ZIP，上传制品并关联部署单元，创建版本组合和固定计划。

```json
{
  "version": 1,
  "targets": [
    {
      "assetId": "b31178d2-c35c-4214-b873-1cc96a059775",
      "cluster": "east",
      "namespace": "orders",
      "deployment": "web",
      "container": "app",
      "image": "registry.example.org/orders/web@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    }
  ]
}
```

发布中心在创建计划时核对清单、资产集合和制品摘要。集群名、命名空间、工作负载、容器和完整镜像地址都随计划固定。

## 授权集群和工作负载

集群管理员在目标命名空间准备好 Deployment，设置元数据标签 `release.next-terminal.io/project` 和 `release.next-terminal.io/unit`，其值分别为项目 ID 和部署单元 ID。记录 Kubernetes 分配的 Deployment UID。已有应用容器的镜像也须固定为同仓库的摘要，发布中心据此保存可恢复的原镜像。

每个集群使用独立的服务账户。下面的角色和绑定仅授权 `orders` 命名空间中的 `web`。先在该命名空间创建名为 `nt-release` 的 ServiceAccount，再由集群管理员应用 RBAC。指定容器和标签的检查由连接器执行。

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: nt-release-web
  namespace: orders
rules:
  - apiGroups: ["apps"]
    resources: ["deployments"]
    resourceNames: ["web"]
    verbs: ["get", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: nt-release-web
  namespace: orders
subjects:
  - kind: ServiceAccount
    name: nt-release
    namespace: orders
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: nt-release-web
```

平台管理员把各集群的 CA、有效服务账户令牌和授权配置文件以只读方式挂载到发布中心后端。将后端环境变量 `NT_RELEASE_KUBERNETES_CONFIG` 设为配置文件的绝对路径。下面示例中的证书和令牌路径也是后端容器内的绝对路径。令牌文件可由现有凭据管理服务轮换。每次操作都会重新读取授权及凭据。

```json
{
  "clusters": [
    {
      "name": "east",
      "server": "https://kube-east.example.org:6443",
      "caFile": "/run/nt-kube/east-ca.crt",
      "tokenFile": "/run/nt-kube/east-token",
      "grants": [
        {
          "projectId": "8a8e3429-0d73-472b-9f6e-8be12871d08d",
          "unitId": "a819a249-74a5-471f-b7f3-9c4dd1c11017",
          "assetId": "b31178d2-c35c-4214-b873-1cc96a059775",
          "namespace": "orders",
          "deployment": "web",
          "container": "app",
          "uid": "60c5447d-f059-408f-b49b-b2a3a3358432",
          "repository": "registry.example.org/orders/web"
        }
      ]
    }
  ]
}
```

第二个集群使用另一个名称、API 地址及配套授权。工作负载被重新创建后 UID 会变化，需核对归属并重新授权。移除某个 grant 即可撤销后续对该目标的操作。

## 发布和恢复

在固定计划详情的「Kubernetes 多集群发布」中找到目标行，核对集群、命名空间、Deployment、容器与镜像，点击「发布」。需要审批的环境先取得当前计划的有效审批。系统先保存原镜像与运行记录，再以 Kubernetes 当前资源版本为条件更新容器镜像。

- **观察**读取集群当前状态。控制器观察到最新代际，且预期的非零副本数、更新副本数和可用副本数一致时，页面显示「全部副本已就绪」。超过 Deployment 的进度期限会单独标记。
- **连接中断**后先观察。若显示「等待应用镜像」或「等待恢复镜像」，可重试对应的操作。连接器通过资源 UID、当前镜像和本次运行标记核对已执行的更改。
- **部分集群失败**时，刷新计划即可查看每个目标的记录。例如 east 已就绪、west 拒绝授权时，修正 west 的授权配置并刷新，在 west 行点「重试此目标」。仅 west 接收请求，east 的运行记录和副本继续生效。
- **恢复原镜像**将这个容器恢复为本次运行记录中的镜像摘要。继续观察可确认原镜像的副本是否全部就绪。另一次发布已经接手时，旧计划的恢复请求会被拒绝。
- **结束跟踪**在发布中心关闭本次记录。需要再次发布时创建新计划。资源的实时状态和正在运行的副本继续由 Kubernetes 管理。

Kubernetes 的 Deployment 控制器负责分批替换副本。发布中心记录的就绪状态来自控制器报告的代际与副本数量。[Deployment 文档](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/) · [资源版本与条件更新](https://kubernetes.io/docs/reference/using-api/api-concepts/)

## 开发验证

在 backend 目录运行 `go test ./internal/platform/projectkube` 校验固定目标清单。将 `NT_TEST_KUBE_BIN` 指向 controller-tools envtest 中包含 kube-apiserver 和 etcd 的目录，可运行同一命令，自动启动临时 API Server 并验证命名空间 RBAC、资源版本冲突、实际镜像更新和恢复。该测试只连接自己建立的回环服务。指定隔离 PostgreSQL 的 `NT_TEST_DATABASE_URL` 后，运行 `go test ./internal/application -run '^TestProjectKubernetesMultiClusterRelease$' -count=1` 可验证双集群发布、故障重试、归属、权限撤销和每个目标的持久记录。
