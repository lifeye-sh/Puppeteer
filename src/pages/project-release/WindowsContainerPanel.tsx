import {useState} from 'react';
import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Select, Space, Table, Typography} from 'antd';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import requests from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Action = 'check' | 'deploy' | 'rollback';
type Receipt = {reason: string; hostBuild?: string; imageBuild?: string};
type Run = {id: string; action: Action; state: string; updatedAt: string; receipt?: Receipt};
const labels = {check:'检查兼容性', deploy:'发布容器', rollback:'回滚至此版本'};
const states: Record<string,string> = {running:'执行中', unknown:'待恢复', succeeded:'已完成', failed:'失败'};
const reasons: Record<string,string> = {
    compatible:'主机与镜像兼容', healthy:'健康检查通过', incompatible:'系统、隔离模式或镜像健康检查不匹配',
    image_unavailable:'目标机缺少固定镜像', isolation_unavailable:'目标机的 Hyper-V 管理及计算服务未就绪',
    restored:'候选版本未通过，已恢复上一健康版本', removed:'首发失败，已移除候选容器', inspect_required:'执行结果待核对',
};
export default function WindowsContainerPanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}){
 const {account}=useBackendRuntime();
 const [selection,setSelection]=useState<string>();
 const targets=plan.targets.flatMap(t=>t.asset?[{value:t.asset.id,label:t.asset.name}]:[]);
 const asset=targets.find(t=>t.value===selection)?.value??targets[0]?.value;
 const eligible=plan.snapshot.unit.mode==='windows-container'&&!plan.snapshotRedacted&&!!asset;
 const path='/projects/'+projectId+'/plans/'+plan.id+'/windows-containers?assetId='+encodeURIComponent(asset??'');
 const history=useQuery({queryKey:['windows-container-runs',account.id,path],queryFn:()=>requests.get<{items:Run[];agentReady:boolean}>(path,{errorMode:'local'}),enabled:eligible,retry:false,refetchInterval:eligible?10000:false});
 const reviews=useQuery({queryKey:['project-release-reviews',account.id,projectId,plan.id],queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),enabled:eligible,retry:false});
 const approval=reviews.data?.items.find(r=>r.state==='approved'&&!r.expired&&!r.contextChanged&&r.requesterId===account.id&&r.snapshotSha256===plan.snapshotSha256);
 const mutation=useMutation({mutationFn:({action,runId}:{action:Action|'resume';runId:string})=>requests.post<Run>(path,{action,runId,reviewId:approval?.id??''},{errorMode:'local'}),onSettled:()=>history.refetch()});
 if(!eligible)return null;
 const canRun=history.data?.agentReady&&reviews.data?.canRequest&&!plan.configurationChanged&&(!reviews.data.requireApproval||!!approval);
 return <Space orientation="vertical" style={{width:'100%'}}>
  <Typography.Text strong>Windows 容器</Typography.Text>
  <Select aria-label="Windows 容器目标" options={targets} value={asset} onChange={setSelection} style={{minWidth:180}}/>
  {history.data&&!history.data.agentReady&&<Alert type="info" title="目标 Agent 尚未连接，或未为此单元授权 Windows 容器。"/>}
  {reviews.data?.requireApproval&&!approval&&<Typography.Text>此环境需要当前申请人的有效审批。</Typography.Text>}
  {reviews.data?.canRequest&&<Space wrap>{(Object.keys(labels) as Action[]).map(action=><Button key={action} disabled={!canRun||mutation.isPending} onClick={()=>mutation.mutate({action,runId:crypto.randomUUID()})}>{labels[action]}</Button>)}</Space>}
  {(history.error||mutation.error||reviews.error)&&<Alert type="error" title={String(history.error?.message??mutation.error?.message??reviews.error?.message)}/>}
  <Table<Run> size="small" rowKey="id" dataSource={history.data?.items??[]} pagination={{pageSize:5}} columns={[
   {title:'操作',render:(_,r)=>labels[r.action]},
   {title:'结果',render:(_,r)=><Space orientation="vertical" size={0}><span>{states[r.state]??r.state}</span>{r.receipt&&<span>{reasons[r.receipt.reason]??r.receipt.reason}</span>}</Space>},
   {title:'主机 / 镜像版本',render:(_,r)=>[r.receipt?.hostBuild??'—',r.receipt?.imageBuild??'—'].join(' / ')},
   {title:'更新时间',render:(_,r)=>new Date(r.updatedAt).toLocaleString()},
   {title:'恢复',render:(_,r)=>(r.state==='unknown'||(r.state==='running'&&Date.now()-Date.parse(r.updatedAt)>240000))&&canRun?<Button size="small" disabled={mutation.isPending} onClick={()=>mutation.mutate({action:'resume',runId:r.id})}>继续原操作</Button>:null},
  ]}/>
 </Space>
}
