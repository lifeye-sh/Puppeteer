import {lazy, Suspense, useState} from 'react';
import {Alert, Button, Checkbox, Drawer, Select, Space, Spin, Typography} from 'antd';
import {useMutation, useQuery, useQueryClient} from '@tanstack/react-query';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';

const Chat = lazy(() => import('@/pages/backend/BackendAIPage'));
type Source = {id: string; assetId: string; kind: string; state: string; reason: string};
type Case = {id: string; source: Source; state: string; allowedAction: string; own: boolean; prompt?: string;
    automatic: boolean;
    decision?: {action: string; reason: string}; turnId?: string; model?: string; changePlanId?: string;
    operationId?: string; outcome?: string; expiresAt: string; createdAt: string};
type Incidents = {sources: Source[]; items: Case[]};
type Evidence = {prompt:string;modelOutput:string;snapshotSha256:string;events:{action:string;result?:string;at:string}[]};
const labels: Record<string, string> = {
    advice: '仅生成建议', reconcile_receipt: '核实原运行回执', restart_service: '重启目标服务一次',
    change_plan: '创建变更计划', no_action: '无需操作', awaiting_model: '等待 AI 分析', ready: '可按授权执行',
    change_required: '需要新的变更计划', dismissed: '分析已结束', cancelled: '已撤销', dispatched: '已受理',
    plan_created: '已创建变更计划', unknown: '结果待核实', failed: '失败', succeeded: '成功', pending: '等待执行',
    queued: '已排队', running: '执行中', uncertain_result: '执行结果不确定', service_health: '服务健康异常',
    configuration: '需要调整配置', insufficient_evidence: '现有信息不足',
    authorized:'已登记授权', suggested:'已记录模型建议', attempt_finished:'执行已返回', automatic_attempt:'后台处理',
    change_plan_created:'已关联新计划', processed:'已处理', needs_review:'需要人工核实', response_received:'已收到回执', check_receipt:'需核实回执',
};
const label = (value: string) => labels[value] ?? value;
const local = {errorMode: 'local'} as const;
export default function PlanAIRepairPanel({projectId,plan,onOpenPlan}:{projectId:string;plan:ReleasePlanDetail;onOpenPlan:(id:string)=>void}){
    const {account,capabilities}=useBackendRuntime();
    const client=useQueryClient();
    const path='/projects/'+projectId+'/plans/'+plan.id+'/ai-repairs';
    const key=['project-ai-repairs',account.id,projectId,plan.id];
    const [open,setOpen]=useState(false);
    const [source,setSource]=useState<string>();
    const [allowed,setAllowed]=useState('advice');
    const [automatic,setAutomatic]=useState(false);
    const [chat,setChat]=useState<Case>();
    const [evidenceFor,setEvidenceFor]=useState<Case>();
    const evidence=useQuery({queryKey:[...key,'evidence',evidenceFor?.id],enabled:!!evidenceFor,retry:false,
        queryFn:()=>requests.get<Evidence>(path+'/'+evidenceFor!.id+'/evidence',local)});
    const [version,setVersion]=useState<string>();
    const [requestId,setRequestId]=useState(()=>crypto.randomUUID());
    const list=useQuery({queryKey:key,queryFn:()=>requests.get<Incidents>(path,local),enabled:open,retry:false,refetchInterval:open?15000:false});
    const reviews=useQuery({queryKey:['project-release-reviews',account.id,projectId,plan.id],queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),enabled:open&&allowed!=='advice',retry:false});
    const versions=useQuery({queryKey:['project-release-versions',account.id,projectId],queryFn:()=>projectReleaseApi.versions(projectId),enabled:open&&list.data?.items.some(v=>v.state==='change_required'),retry:false});
    const review=reviews.data?.items.find(r=>r.state==='approved'&&!r.expired&&!r.contextChanged&&r.requesterId===account.id);
    const selected=list.data?.sources.find(s=>s.id===source);
    const canAnalyze=capabilities.features['ai.chat']?.state==='available';
    const assetName=(s:Source)=>plan.targets.find(t=>t.asset?.id===s.assetId)?.asset?.name??s.assetId;
    const mutation=useMutation({mutationFn:async ({id,action}:{id?:string;action:string})=>{
        if(!id){
            await requests.post(path,{id:requestId,sourceRunId:source,allowedAction:allowed,automatic,snapshotSha256:plan.snapshotSha256,reviewId:allowed==='advice'?'':review?.id??''},local);
            setSource(undefined);setAllowed('advice');setAutomatic(false);setRequestId(crypto.randomUUID());return;
        }
        const url=path+'/'+id+'/';
        if(action==='new-plan'){
            const next=await requests.post<{id:string}>(url+action,{releaseVersionId:version??plan.releaseVersionId},local);
            await client.invalidateQueries({queryKey:['project-release-plans',account.id,projectId]});
            onOpenPlan(next.id);return;
        }
        await requests.post(url+action,{},local);
        if(action==='analyze'){
            const result=await requests.get<Incidents>(path,local);
            client.setQueryData(key,result);
            if(result.items.find(v=>v.id===id)?.state==='ready') await requests.post(url+'execute',{},local);
        }
    },onSettled:()=>client.invalidateQueries({queryKey:key})});
    const run=(action:string,id?:string)=>mutation.mutate({id,action});
    return <details onToggle={e=>setOpen(e.currentTarget.open)}>
        <summary>AI 故障分析与受控修复</summary>
        {open&&<Space orientation="vertical" style={{width:'100%',paddingBlock:12}}>
            {(list.error||mutation.error)&&<Alert type="error" title={(list.error||mutation.error)?.message}/>}
            {list.data?.sources.length===0&&<Typography.Text type="secondary">此计划暂无失败或结果待核实的发布记录。</Typography.Text>}
            {!!list.data?.sources.length&&canAnalyze&&<Space wrap>
                <Select aria-label="故障记录" placeholder="选择故障记录" style={{minWidth:220}} value={source} onChange={id=>{setSource(id);setAllowed('advice');setAutomatic(false);setRequestId(crypto.randomUUID());}}
                    options={list.data.sources.map(s=>({value:s.id,label:assetName(s)+' · '+label(s.state)+' · '+s.id.slice(0,8)}))}/>
                <Select aria-label="本次授权动作" value={allowed} onChange={v=>{setAllowed(v);setAutomatic(false);setRequestId(crypto.randomUUID());}} options={[
                    'advice',...(selected?.state==='unknown'&&selected.reason!=='restored_requires_review'?['reconcile_receipt']:[]),
                    ...(selected?.state==='failed'&&['windows-service','systemd'].includes(selected.kind)?['restart_service']:[]),
                ].map(value=>({value,label:label(value)}))}/>
                <Checkbox checked={automatic} onChange={e=>{setAutomatic(e.target.checked);setRequestId(crypto.randomUUID());}}>AI 回复后自动处理</Checkbox>
                <Button disabled={!selected||allowed!=='advice'&&(plan.configurationChanged||!reviews.data||reviews.data.requireApproval&&!review)} loading={mutation.isPending} onClick={()=>run('create')}>创建分析</Button>
            </Space>}
            {allowed!=='advice'&&selected&&<Typography.Text type="secondary">授权有效期 30 分钟。{automatic?'AI 回复后，即使页面已关闭，发布中心也可按授权处理所选目标。':'读取 AI 建议时，发布中心可对所选目标执行已授权动作。'}{reviews.data?.requireApproval&&!review?'请先在本计划取得有效审批。':''}</Typography.Text>}
            {!canAnalyze&&list.data&&<Typography.Text type="secondary">启用 AI 助手后可以发起分析。</Typography.Text>}
            {list.data?.items.map(v=>{
                const live=Date.parse(v.expiresAt)>Date.now();
                const stateLabel=!live&&['awaiting_model','ready'].includes(v.state)?'授权已到期':label(v.state);
                return <section key={v.id}><Typography.Text strong>{assetName(v.source)} · {stateLabel}{v.outcome?' · '+label(v.outcome):''}</Typography.Text>
                    <div>原运行 {v.source.id.slice(0,8)} · {label(v.allowedAction)} · {v.automatic?'自动处理':'手动处理'} · {new Date(v.createdAt).toLocaleString()}</div>
                    {v.decision&&<div>模型建议 {label(v.decision.action)} · {label(v.decision.reason)} · {v.model}</div>}
                    {v.operationId&&<div>操作记录 {v.operationId}</div>}
                    {v.own&&<Space wrap>
                        <Button size="small" onClick={()=>setEvidenceFor(v)}>查看原始记录</Button>
                        {v.state==='awaiting_model'&&live&&canAnalyze&&<><Button size="small" onClick={()=>setChat(v)}>打开本次分析</Button>
                            <Button size="small" disabled={mutation.isPending} onClick={()=>run('analyze',v.id)}>{v.allowedAction==='advice'?'读取建议':'读取并按授权处理'}</Button></>}
                        {['ready','dispatched'].includes(v.state)&&live&&!['succeeded','failed','cancelled'].includes(v.outcome??'')&&<Button size="small" disabled={mutation.isPending} onClick={()=>run('execute',v.id)}>继续处理</Button>}
                        {['awaiting_model','ready'].includes(v.state)&&<Button size="small" disabled={mutation.isPending} onClick={()=>run('cancel',v.id)}>撤销授权</Button>}
                        {v.state==='change_required'&&plan.canEdit&&<><Select aria-label="变更计划版本" value={version??plan.releaseVersionId} onChange={setVersion} options={versions.data?.items.map(item=>({value:item.id,label:item.name}))}/>
                            <Button size="small" disabled={mutation.isPending} onClick={()=>run('new-plan',v.id)}>生成新计划并复审</Button></>}
                    </Space>}
                    {v.changePlanId&&<Button type="link" onClick={()=>onOpenPlan(v.changePlanId!)}>打开新计划</Button>}
                </section>;
            })}
            {list.data&&<Button size="small" loading={list.isFetching} onClick={()=>void list.refetch()}>刷新修复记录</Button>}
        </Space>}
        <Drawer title="分析本次发布故障" open={!!chat} size={1000} onClose={()=>setChat(undefined)} destroyOnHidden>
            {chat?.prompt&&<><Typography.Paragraph>确认部署单元元数据后，发送预填的问题。回答完成后回到本计划读取建议。</Typography.Paragraph>
                <Suspense fallback={<Spin/>}><Chat key={chat.id} embedded initialScope={{contextType:'project-unit',contextId:plan.unitId}} initialText={chat.prompt}/></Suspense></>}
        </Drawer>
        <Drawer title="修复原始记录" open={!!evidenceFor} size={700} onClose={()=>setEvidenceFor(undefined)} destroyOnHidden>
            {evidence.isFetching&&<Spin/>}
            {evidence.error&&<Alert type="error" title={evidence.error.message}/>}
            {evidence.data&&evidenceFor&&<Space orientation="vertical" style={{width:'100%'}}>
                <span>原运行 <Typography.Text copyable>{evidenceFor.source.id}</Typography.Text></span>
                <span>计划快照 <Typography.Text copyable style={{overflowWrap:'anywhere'}}>{evidence.data.snapshotSha256}</Typography.Text></span>
                {evidenceFor.turnId&&<span>模型 {evidenceFor.model} · 对话轮次 <Typography.Text copyable>{evidenceFor.turnId}</Typography.Text></span>}
                <strong>提交给模型的问题</strong><Typography.Paragraph>{evidence.data.prompt}</Typography.Paragraph>
                {evidence.data.modelOutput&&<><strong>采纳的原始回答</strong><pre style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{evidence.data.modelOutput}</pre></>}
                <strong>处理时间线</strong>
                <ul>{evidence.data.events.map((event,i)=><li key={i}>{new Date(event.at).toLocaleString()} · {label(event.action)}{event.result?' · '+label(event.result):''}</li>)}</ul>
            </Space>}
        </Drawer>
    </details>;
}
