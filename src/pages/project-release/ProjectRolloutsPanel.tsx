import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useRef, useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Checkbox, Form, Input, InputNumber, Select, Space, Table, Tag, Typography} from 'antd';
import {projectReleaseApi, type DeploymentUnit, type ProjectConfiguration} from '@/api/project-release-api';
import {rolloutApi, type Rollout, type RolloutAction, type RolloutInput, type RolloutTarget} from '@/api/project-rollout-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

const labels: Record<string,string> = {
    waiting:'等待开放',active:'执行中',paused:'已暂停',succeeded:'成功',aborted:'已终止',
    pending:'待执行',queued:'已入队',running:'执行中',failed:'失败',cancelled:'已取消',unknown:'待核实',
    created:'创建编排',open:'开放批次',resume:'确认并继续',advance:'验收批次',pause:'暂停',abort:'终止',admitted:'接纳运行',
    retry:'恢复失败目标',automatic_pause:'自动暂停',restore_pause:'恢复后暂停',failure_limit:'超过失败阈值',operator:'人工操作',restored:'恢复隔离',
};
const readableError = (cause: unknown) => cause instanceof Error ? cause.message : '操作失败，请刷新并查看运行记录。';
function supportsRollout(unit?: DeploymentUnit) {
    if(unit?.targetOS==='windows') return ['windows-service','iis-static','iis-aspnet','iis-proxy'].includes(unit.mode);
    return unit?.targetOS==='linux' && ['files','docker-compose','systemd'].includes(unit.mode);
}

export default function ProjectRolloutsPanel({configuration,onClose,onOpenPlan}: {
    configuration: ProjectConfiguration; onClose: () => void; onOpenPlan: (unitId: string, planId: string) => void;
}) {
    const {account} = useBackendRuntime();
    const project = configuration.project.id;
    const [selected,setSelected] = useState('');
    const [creating,setCreating] = useState(false);
    const [busy,setBusy] = useState(false);
    const [error,setError] = useState('');
    const [name,setName] = useState('');
    const [planIds,setPlanIds] = useState<string[]>([]);
    const [deps,setDeps] = useState<Record<string,string[]>>({});
    const [size,setSize] = useState(1);
    const [limit,setLimit] = useState(0);
    const [minimum,setMinimum] = useState(0);
    const [traffic,setTraffic] = useState<RolloutInput['trafficMode']>('downtime');
    const [healthy,setHealthy] = useState<number|null>(null);
    const [drained,setDrained] = useState(false);
    const [serving,setServing] = useState(false);
    const [note,setNote] = useState('');
    const attempt = useRef({payload:'',key:''});
    const resetEvidence = () => {setHealthy(null);setDrained(false);setServing(false);setNote('');};
    const list = useQuery({queryKey:['project-rollouts',account.id,project],queryFn:()=>rolloutApi.list(project),retry:false});
    const plans = useQuery({queryKey:['project-release-plans',account.id,project],queryFn:()=>projectReleaseApi.plans(project),retry:false});
    const detail = useQuery({queryKey:['project-rollout',account.id,project,selected],queryFn:()=>rolloutApi.detail(project,selected),enabled:!!selected,refetchInterval:10000,retry:false});
    const d = detail.error ? undefined : detail.data;
    const plan = (id: string) => plans.data?.items.find(p=>p.id===id);
    const unit = (id: string) => configuration.units.find(u=>u.id===id);
    const options = (plans.data?.items ?? []).filter(p=>p.rolloutEligible&&supportsRollout(unit(p.unitId))).map(p=>({value:p.id,label:p.name}));
    const canWrite = !configuration.project.archived && configuration.project.accessRole !== 'viewer';
    const mutate = async (fn: () => Promise<void>) => {
        if (busy) return;
        setBusy(true);setError('');
        try {await fn();}
        catch (e) {setError(readableError(e));}
        finally {await list.refetch();if(selected) await detail.refetch();setBusy(false);}
    };
    const create = () => mutate(async()=>{
        const data = {name:name.trim(),steps:planIds.map(id=>({planId:id,dependsOn:(deps[id]??[]).filter(dep=>planIds.includes(dep))})),batchSize:size,failureLimit:limit,minAvailable:minimum,trafficMode:traffic};
        const payload=JSON.stringify(data);
        if(attempt.current.payload!==payload) attempt.current={payload,key:crypto.randomUUID()};
        const item=await rolloutApi.create(project,{...data,idempotencyKey:attempt.current.key});
        setSelected(item.id);setCreating(false);resetEvidence();setName('');setPlanIds([]);setDeps({});attempt.current={payload:'',key:''};
    });
    const change = (action: RolloutAction) => mutate(async()=>{
        if(!d) return;
        await rolloutApi.change(project,d.id,action,{version:d.version,healthy:healthy??undefined,drained,serving,note:note.trim()});
        resetEvidence();
    });
    // Every dispatch goes through the ordinary per-platform run API, which
    // validates the current actor, approval, capacity gate and pinned plan.
    const runBatch = () => mutate(async()=>{
        if(!d) return;
        const targets=d.targets.filter(t=>t.batch===d.batch&&(t.state==='pending'||t.state==='queued'));
        if(!targets.length) return;
        const p=plan(targets[0].planId);
        if(!p) throw new Error('固定计划不可用');
        const deployUnit=unit(p.unitId);
        if(!deployUnit || !supportsRollout(deployUnit)) throw new Error('部署模式不可用');
        const mode=deployUnit.mode;
        const approvals=await projectReleaseApi.planReviews(project,p.id);
        const approval=approvals.items.find(v=>v.requesterId===account.id&&v.state==='approved'&&!v.expired&&!v.contextChanged&&v.snapshotSha256===p.snapshotSha256);
        if(approvals.requireApproval&&!approval) throw new Error('请在固定计划中取得有效审批。');
        for(const target of targets){
            const input={assetId:target.assetId,idempotencyKey:crypto.randomUUID(),reviewId:approval?.id??'',snapshotSha256:p.snapshotSha256,rollout:{id:d.id,version:d.version}};
            if(mode==='windows-service'){await projectReleaseApi.startWindowsRun(project,p.id,input);continue;}
            if(mode==='systemd'){
                const run=target.runId??(await projectReleaseApi.createServiceRun(project,p.id,input)).id;
                await projectReleaseApi.startServiceRun(project,run);
            }else{
                const run=target.runId??(await projectReleaseApi.createFileRun(project,p.id,input)).id;
                await projectReleaseApi.startFileRun(project,run);
            }
        }
    });
    const refresh = () => {void list.refetch();if(selected)void detail.refetch();};
    const gateFresh = !!d?.gateUntil && Date.parse(d.gateUntil)>Date.now();
    const editable=canWrite&&!busy;
    const live=d&&d.state!=='succeeded'&&d.state!=='aborted';
    const choose=(r:Rollout)=>{setSelected(r.id);setCreating(false);setError('');resetEvidence();};
    return <ProjectWorkspacePanel title="多组件滚动发布" open onClose={onClose} size="large">
        <Space orientation="vertical" style={{width:'100%'}} size="middle">
        <Space><Button disabled={!editable} onClick={()=>{setCreating(true);setSelected('');setError('');}}>新建编排</Button><Button onClick={refresh} disabled={busy}>刷新</Button></Space>
        {(error||list.error||plans.error||detail.error)&&<Alert type="error" title={error||list.error?.message||plans.error?.message||detail.error?.message}/>}
        {!!list.data?.items.length&&<Select style={{width:'100%'}} placeholder="选择滚动发布" value={selected||undefined} onChange={id=>{const r=list.data.items.find(item=>item.id===id);if(r)choose(r);}} disabled={busy} options={list.data.items.map(r=>({value:r.id,label:r.name+' · '+labels[r.state]+' · 批次 '+r.batch}))}/>}
        {!list.isPending&&!list.error&&!list.data?.items.length&&!creating&&<Typography.Text type="secondary">暂无滚动发布</Typography.Text>}
        {creating&&<Form layout="vertical" disabled={!editable} onFinish={create}>
            <Form.Item label="名称" required><Input maxLength={64} value={name} onChange={e=>setName(e.target.value)}/></Form.Item>
            <Form.Item label="同一环境和发布版本的固定计划" required><Select mode="multiple" options={options} value={planIds} onChange={setPlanIds}/></Form.Item>
            {planIds.length>1&&planIds.map(id=><Form.Item key={id} label={(plan(id)?.name??id)+' 依赖的先行计划'}><Select mode="multiple" value={(deps[id]??[]).filter(dep=>planIds.includes(dep))} options={options.filter(p=>planIds.includes(p.value)&&p.value!==id)} onChange={v=>setDeps({...deps,[id]:v})}/></Form.Item>)}
            <Space wrap>
                <Form.Item label="每批最多目标"><InputNumber min={1} max={64} value={size} onChange={n=>{setSize(n??1);setLimit(Math.min(limit,(n??1)-1));}}/></Form.Item>
                <Form.Item label="每批容许失败数"><InputNumber min={0} max={size-1} value={limit} onChange={n=>setLimit(n??0)}/></Form.Item>
                <Form.Item label="批外最少健康实例"><InputNumber min={0} max={255} value={minimum} onChange={n=>setMinimum(n??0)}/></Form.Item>
            </Space>
            <Form.Item label="流量策略"><Select value={traffic} options={[{value:'downtime',label:'分批停机发布'},{value:'external-drain',label:'逐批确认外部摘流'}]} onChange={setTraffic}/></Form.Item>
            <Space><Button type="primary" htmlType="submit" loading={busy} disabled={!name.trim()||!planIds.length}>保存编排</Button><Button onClick={()=>setCreating(false)}>取消</Button></Space>
        </Form>}
        {d&&<>
            <Typography.Title level={5}>{d.name} · 第 {d.batch} 批 <Tag>{labels[d.state]}</Tag></Typography.Title>
            <Typography.Text>每批最多 {d.batchSize} 个目标，容许 {d.failureLimit} 个失败，批外至少 {d.minAvailable} 个健康实例。{d.trafficMode==='external-drain'?'操作者逐批确认外部摘流。':'按分批停机执行。'}{d.reason&&(' 当前原因：'+(labels[d.reason]??d.reason))}</Typography.Text>
            <Table<RolloutTarget> size="small" pagination={{pageSize:8}} rowKey={t=>t.planId+t.assetId} dataSource={d.targets} columns={[
                {title:'批次',dataIndex:'batch',width:54},{title:'固定计划',render:(_,t)=><Button type="link" onClick={()=>onOpenPlan(t.unitId,t.planId)}>{plan(t.planId)?.name??t.planId}</Button>},
                {title:'目标资产',dataIndex:'assetId',ellipsis:true},{title:'状态',render:(_,t)=>t.verified?'回执已验证':t.state==='succeeded'?'回执与当前实例不符':labels[t.state]??t.state},
            ]}/>
            {live&&d.targets.some(t=>t.state==='unknown')&&<Alert type="warning" title="请在对应固定计划的运行记录中核实未决结果，再继续本批。"/>}
            {live&&d.targets.some(t=>t.state==='failed'||t.state==='cancelled')&&<Alert type="info" title="排除失败原因后填写恢复说明，再重新确认容量。已验证成功的目标会保留。"/>}
            {live&&canWrite&&<>
                <Form layout="vertical" disabled={busy}>
                    <Form.Item label="本单元在本批之外仍健康的实例数"><InputNumber min={0} max={256} value={healthy} onChange={setHealthy}/></Form.Item>
                    {d.trafficMode==='external-drain'&&<Form.Item><Checkbox checked={drained} onChange={e=>setDrained(e.target.checked)}>已在负载均衡器完成本批目标摘流并确认连接已排空</Checkbox></Form.Item>}
                    {d.state==='active'&&<Form.Item><Checkbox checked={serving} onChange={e=>setServing(e.target.checked)}>{d.trafficMode==='external-drain'?'已确认本批全部目标健康并已恢复接流':'已确认本批全部目标可用'}</Checkbox></Form.Item>}
                    <Form.Item label="摘流依据、失败恢复或终止说明"><Input.TextArea maxLength={500} rows={2} value={note} onChange={e=>setNote(e.target.value)}/></Form.Item>
                </Form>
                <Space wrap>
                    {d.state==='waiting'&&<Button disabled={busy||healthy===null} onClick={()=>change('open')}>开放本批</Button>}
                    {(d.state==='paused'||d.state==='active')&&<Button disabled={busy||healthy===null} onClick={()=>change('resume')}>{d.state==='paused'?'确认并继续':'重新确认容量 / 恢复失败目标'}</Button>}
                    {d.state==='active'&&<><Button type="primary" disabled={busy||!gateFresh} onClick={runBatch}>执行本批待运行目标</Button><Button disabled={busy||healthy===null||!serving} onClick={()=>change('advance')}>核对健康并验收本批</Button></>}
                    {d.state!=='paused'&&<Button disabled={busy} onClick={()=>change('pause')}>暂停</Button>}
                    <Button danger disabled={busy||!note.trim()} onClick={()=>change('abort')}>终止编排</Button>
                </Space>
                {d.gateUntil&&<Typography.Text type="secondary">容量确认有效至 {new Date(d.gateUntil).toLocaleTimeString()}</Typography.Text>}
            </>}
            <Typography.Title level={5}>最近操作</Typography.Title>
            {d.events.map((event,i)=><Typography.Text key={event.createdAt+i}>{new Date(event.createdAt).toLocaleString()} · 第 {event.batch} 批 · {labels[event.action]??event.action}{event.details.note?' · '+event.details.note:''}{event.details.priorRunId?' · '+event.details.priorRunId:''}</Typography.Text>)}
        </>}
        </Space>
    </ProjectWorkspacePanel>;
}
