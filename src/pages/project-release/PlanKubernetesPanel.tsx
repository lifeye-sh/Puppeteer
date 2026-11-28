import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Popconfirm, Space, Table, Tag, Typography} from 'antd';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Target = {
    assetId: string; cluster: string; namespace: string; deployment: string;
    container: string; image: string; authorized: boolean; lastFailure?: string;
    run?: {id: string; previousImage: string; state: string};
};
type Listing = {items: Target[]; canDeploy: boolean; canOperate: boolean};
type Action = 'deploy' | 'observe' | 'rollback' | 'retire';

const labels: Record<string,string> = {
    prepared: '等待应用镜像', progressing: '分批更新中', ready: '全部副本已就绪',
    failed: '发布超过进度期限', rollback_pending: '等待恢复镜像', rolling_back: '正在恢复副本',
    rollback_failed: '恢复超过进度期限', restored: '原镜像已恢复', superseded: '已结束跟踪',
};
const failures: Record<string,string> = {denied:'集群拒绝授权',drift:'工作负载归属或版本已变化',unavailable:'未收到集群确认'};

export default function PlanKubernetesPanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}) {
    const {account}=useBackendRuntime();
    const visible=plan.snapshot.unit.mode==='kubernetes'&&!plan.snapshotRedacted;
    const path='/projects/'+projectId+'/plans/'+plan.id+'/kubernetes';
    const list=useQuery({queryKey:['project-kubernetes',account.id,projectId,plan.id],
        queryFn:()=>requests.get<Listing>(path,{errorMode:'local'}),enabled:visible,retry:false});
    const reviews=useQuery({queryKey:['project-release-reviews',account.id,projectId,plan.id],
        queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),enabled:visible&&!!list.data?.canDeploy,retry:false});
    const review=reviews.data?.items.find(r=>r.state==='approved'&&!r.expired&&!r.contextChanged&&r.requesterId===account.id&&r.snapshotSha256===plan.snapshotSha256);
    const allowed=!!reviews.data&&(!reviews.data.requireApproval||!!review)&&!reviews.error;
    const mutation=useMutation({mutationFn:({row,action}:{row:Target;action:Action})=>
        requests.post(path,{assetId:row.assetId,reviewId:review?.id??'',action},{errorMode:'local'}),onSettled:()=>list.refetch()});
    if(!visible)return null;
    const act=(row:Target,action:Action)=>mutation.mutate({row,action});
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Typography.Text strong>Kubernetes 多集群发布</Typography.Text>
        <Typography.Text type="secondary">每行对应一个目标集群中的 Deployment。发布会更新指定容器的镜像。点击「观察」可读取副本就绪情况。</Typography.Text>
        {reviews.data?.requireApproval&&!review&&<Typography.Text type="secondary">发布或恢复前，请先取得当前计划的有效审批。</Typography.Text>}
        {(mutation.error||list.error||reviews.error)&&<Alert type="error" showIcon title={(mutation.error||list.error||reviews.error)?.message}/>}
        <Button size="small" onClick={()=>void list.refetch()}>刷新记录</Button>
        <Table<Target> size="small" rowKey="assetId" scroll={{x:760}} loading={list.isLoading} dataSource={list.data?.items??[]} pagination={{pageSize:5}}
            columns={[
                {title:'集群 / 命名空间',render:(_,r)=><>{r.cluster} / {r.namespace}</>},
                {title:'工作负载',render:(_,r)=><>{r.deployment} / {r.container}</>},
                {title:'镜像',render:(_,r)=><Space orientation="vertical" size={0}><Typography.Text style={{overflowWrap:'anywhere'}} copyable>{r.image}</Typography.Text>
                    {r.run&&<Typography.Text type="secondary" style={{overflowWrap:'anywhere'}}>发布前 {r.run.previousImage}</Typography.Text>}</Space>},
                {title:'状态',render:(_,r)=><Space orientation="vertical" size={0}><Tag>{r.run?labels[r.run.state]??r.run.state:'待发布'}</Tag>{r.lastFailure&&<Typography.Text type="danger">{failures[r.lastFailure]}</Typography.Text>}{!r.authorized&&<span>集群尚未授权</span>}</Space>},
                {title:'操作',render:(_,r)=>{
                    const state=r.run?.state;
                    const busy=mutation.isPending||!!list.error;
                    return <Space wrap>
                    {list.data?.canDeploy&&r.authorized&&(!state||state==='prepared')&&<Popconfirm title={`将镜像发布到 ${r.cluster}/${r.namespace}/${r.deployment}？`} onConfirm={()=>act(r,'deploy')}>
                        <Button size="small" disabled={busy||!allowed}>{r.lastFailure?'重试此目标':state?'继续发布':'发布'}</Button></Popconfirm>}
                    {list.data?.canOperate&&r.authorized&&state&&state!=='superseded'&&<Button size="small" disabled={busy} onClick={()=>act(r,'observe')}>观察</Button>}
                    {list.data?.canDeploy&&r.authorized&&state&&['progressing','ready','failed','rollback_pending'].includes(state)&&<Popconfirm title="恢复此目标发布前的镜像？" onConfirm={()=>act(r,'rollback')}>
                        <Button size="small" disabled={busy||!allowed}>{state==='rollback_pending'?'继续恢复':'恢复原镜像'}</Button></Popconfirm>}
                    {list.data?.canOperate&&state&&state!=='superseded'&&<Popconfirm title="结束后只能通过新计划再次发布，当前集群继续使用现有镜像。"
                        onConfirm={()=>act(r,'retire')}><Button size="small" disabled={busy}>结束跟踪</Button></Popconfirm>}
                    </Space>;
                }},
            ]}/>
    </Space>;
}
