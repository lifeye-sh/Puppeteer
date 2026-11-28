import WindowsRollbackButton from './WindowsRollbackButton';
import WindowsOperationsButton from './WindowsOperationsButton';
import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Modal, Popconfirm, Select, Space, Spin, Table, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type FileRunInput, type ReleasePlanDetail, type WindowsRun, type WindowsRuntimeObservation} from '@/api/project-release-api';

const stepNames: Record<string,string> = {stop_previous:'停止原服务',install_candidate:'安装候选服务',verify_identity:'核实服务身份',start_candidate:'启动候选服务',health_candidate:'检查候选服务健康',stop_candidate:'停止失败候选',restore_previous:'恢复旧服务配置',start_previous:'启动上一版本',health_previous:'核实恢复结果'};
const states: Record<WindowsRun['state'], string> = {running: '发布中', succeeded: '健康检查通过', failed: '发布失败', cancelled: '已取消', unknown: '结果未知'};
const reasons: Record<string, string> = {runtime_package_ready:'已校验运行时包和消费服务 ACL',healthy: '服务已启动且健康检查通过', health_failed_stopped: '候选服务健康检查失败，已停止', health_failed_restored: '已恢复上一健康版本', interrupted_verified: '中断后已核实服务状态', expired_preparation_abandoned: '已核实未执行并终止准备', cancel_requested_after_dispatch: '已请求停止，等待核实', restored_requires_review: '备份恢复后已隔离', dispatch_result_unknown: '未收到完整回执，目标仍被占用'};

function WindowsRuntimeButton({projectId, runId}: {projectId: string; runId: string}) {
    const [open, setOpen] = useState(false);
    const [logs,setLogs]=useState(false);
    const {account}=useBackendRuntime();
    const output=useQuery({queryKey:['windows-logs',account.id,projectId,runId],queryFn:()=>projectReleaseApi.windowsLogs(projectId,runId),enabled:open&&logs,retry:false,staleTime:0,gcTime:0});
    const {data, error, isFetching} = useQuery({
        queryKey: ['windows-runtime', account.id,projectId, runId],
        queryFn: () => projectReleaseApi.windowsRuntime(projectId, runId),
        enabled: open, retry: false, staleTime: 0, gcTime: 0,
    });
    const stateNames: Record<WindowsRuntimeObservation['state'], string> = {absent:'服务不存在', definition_changed:'服务配置已改变', running:'运行中', stopped:'已停止'};
    const healthNames: Record<WindowsRuntimeObservation['health'], string> = {healthy:'通过', unhealthy:'失败', not_running:'服务未运行', unverified:'未核实'};
    return <>
        <Button onClick={()=>setOpen(true)}>查询服务状态</Button>
        <Modal title="当前 Windows 服务状态" open={open} onCancel={()=>{setOpen(false);setLogs(false);}} footer={null}>
            {isFetching ? '正在读取目标资产…' : error ? <Alert type="error" title={error.message}/> : data && <Space orientation="vertical">
                <span>服务状态　{stateNames[data.state]}</span>
                <span>健康检查　{healthNames[data.health]}</span>
                <span>制品与身份　{data.integrity==='verified' ? '已核实' : '未核实'}</span>
                {data.processId>0 && <span>进程 ID　{data.processId}</span>}
                <span>核实时间　{new Date(data.checkedAt).toLocaleString()}</span>
                {data.state==='running' && <Button onClick={()=>logs ? void output.refetch() : setLogs(true)} loading={output.isFetching}>{logs?'刷新日志':'读取当前进程日志'}</Button>}
                {logs && output.error && <Alert type="error" title={output.error.message}/>}
                {logs && !output.isFetching && !output.error && output.data && <><span>进程 {output.data.processId} · {new Date(output.data.observedAt).toLocaleTimeString()}{output.data.truncated?' · 仅显示最近内容':''}</span><pre style={{whiteSpace:'pre-wrap',overflowWrap:'anywhere'}}>{output.data.text || '此进程暂无可读取的日志。'}</pre></>}
            </Space>}
        </Modal>
    </>;
}

function statusLabel(run: WindowsRun) {
    if (run.state === 'running') return run.executionPrepared ? '正在切换服务' : '正在准备版本';
    return run.reason === 'runtime_package_ready' ? '运行时已就绪' : states[run.state];
}

function RunReceipt({run}: {run: WindowsRun}) {
    return <Space orientation="vertical">
        {run.preparedExecutable && <Typography.Text copyable>{run.preparedExecutable}</Typography.Text>}
        <Typography.Text>{run.revision != null && '执行修订 '+run.revision+' · '}最后更新 {new Date(run.updatedAt).toLocaleString()}</Typography.Text>
        {run.currentSha256 && <Typography.Text copyable>健康制品 SHA-256 {run.currentSha256}</Typography.Text>}
        {run.retention && <Typography.Text>旧版本清理{run.retention === 'complete' ? '已完成' : '待后续健康发布继续'}</Typography.Text>}
        {!!run.steps?.length && <ol>{run.steps.map(step => <li key={step.name}>{stepNames[step.name] ?? step.name} · {step.state === 'succeeded' ? '成功' : step.state === 'failed' ? '失败' : '中断时仍在执行'}</li>)}</ol>}
    </Space>;
}

type Props = {projectId: string; plan: ReleasePlanDetail; assetId?: string; compatible: boolean; onPlanPrepared:(id:string)=>void; selectedRun?:string; onSelectRun?:(id?:string)=>void};

export default function PlanWindowsRunsPanel({projectId,plan,assetId,compatible,onPlanPrepared,selectedRun,onSelectRun}: Props) {
    const environmentOnly = !!plan.snapshot.runtime?.deployment?.windowsService?.runtimeConsumerUnit;
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const [page,setPage] = useState(1);
    const [reviewId,setReviewId] = useState<string>();
    const [publishing,setPublishing] = useState(false);
    const [acting,setActing] = useState(false);
    const [error,setError] = useState('');
    const [localRun, setLocalRun] = useState<string>();
    const selected = onSelectRun ? selectedRun : localRun;
    const select = onSelectRun ?? setLocalRun;
    const pending = useRef<FileRunInput | null>(null);
    const key = ['project-windows-runs',account.id,projectId,plan.id];
    const history = useQuery({queryKey: [...key,page], queryFn: () => projectReleaseApi.windowsRuns(projectId,plan.id,page), retry: false,refetchInterval: 5000});
    const detail = useQuery({
        queryKey:[...key,'detail',selected], enabled:!!selected, retry:false, refetchInterval:5000,
        queryFn:() => projectReleaseApi.windowsRuns(projectId,plan.id,1,selected),
    });
    const run = detail.data?.items.find(item => item.id.toLowerCase() === selected?.toLowerCase());
    const reviews = useQuery({queryKey: ['project-release-reviews',account.id,projectId,plan.id], queryFn: () => projectReleaseApi.planReviews(projectId,plan.id), retry: false,refetchInterval: 15000});
    const approvals = reviews.data?.items.filter(r=>r.requesterId===account.id && r.state==='approved' && !r.expired && !r.contextChanged) ?? [];
    const canStart = compatible && !!assetId && !plan.configurationChanged && !!reviews.data && !reviews.error && !history.error && (!reviews.data.requireApproval || approvals.some(r=>r.id===reviewId));
    const refresh = () => Promise.all([client.invalidateQueries({queryKey:key}),client.invalidateQueries({queryKey:['project-release-history',account.id,projectId]})]);
    const mutate = async (publish: boolean,fn: ()=>Promise<unknown>) => {
        const setBusy = publish ? setPublishing : setActing;
        setBusy(true);setError('');
        try {await fn();} catch(cause) {setError((cause as Error).message);}
        finally {await refresh();setBusy(false);}
    };
    const start = () => {
        if (!assetId || !canStart) return;
        if (!pending.current || pending.current.assetId!==assetId || pending.current.reviewId!==(reviewId ?? '') || pending.current.snapshotSha256!==plan.snapshotSha256) {
            pending.current = {assetId,reviewId:reviewId ?? '',snapshotSha256:plan.snapshotSha256,idempotencyKey:crypto.randomUUID()};
        }
        const input = pending.current;
        void mutate(true,async () => {await projectReleaseApi.startWindowsRun(projectId,plan.id,input);pending.current=null;setPage(1);});
    };
    const actions = (r:WindowsRun) => <Space wrap>
        {r.canPrepareRollback && <WindowsRollbackButton project={projectId} run={r.id} onPlanPrepared={onPlanPrepared}/>}
        {r.canManageOperations && <WindowsOperationsButton projectId={projectId} runId={r.id} canStart={r.canReadRuntime && !!r.currentSha256}/>}
        {r.canReadRuntime && <WindowsRuntimeButton projectId={projectId} runId={r.id}/>}
        {r.canCancel && <Popconfirm title="停止等待此次发布并保留目标占用？" onConfirm={()=>mutate(false,()=>projectReleaseApi.windowsRunAction(projectId,r.id,'cancel'))}>
            <Button disabled={acting}>请求停止</Button>
        </Popconfirm>}
        {r.canReconcile && <Popconfirm title="核实服务状态并结束未执行的准备？" onConfirm={()=>mutate(false,()=>projectReleaseApi.windowsRunAction(projectId,r.id,'reconcile'))}>
            <Button disabled={acting}>核实结果</Button>
        </Popconfirm>}
    </Space>;
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Typography.Title level={5}>{environmentOnly ? 'Windows 运行时包准备' : 'Windows 服务发布'}</Typography.Title>
        {(error || history.error || reviews.error) && <Alert type="error" title={error || history.error?.message || reviews.error?.message}/>}
        <Space wrap>
            {reviews.data?.requireApproval && <Select style={{minWidth:240}} placeholder="选择当前计划的有效审批" value={reviewId} onChange={setReviewId} options={approvals.map(r=>({value:r.id,label:r.reason}))}/>}
            <Popconfirm title={environmentOnly ? "将已审查的运行时包准备到所选资产？" : "将固定制品发布到所选 Windows 服务？"} description={environmentOnly ? "Agent 将校验包内入口并固定消费服务 SID 的读取权限。" : "服务将切换到候选版本并执行健康检查。"} okText={environmentOnly ? "准备" : "发布"} cancelText="取消" onConfirm={start} disabled={!canStart || publishing || acting}>
                <Button type="primary" disabled={!canStart || publishing || acting} loading={publishing}>{environmentOnly ? '准备到所选资产' : '发布到所选资产'}</Button>
            </Popconfirm>
        </Space>
        <Table<WindowsRun> size="small" rowKey="id" loading={history.isPending} dataSource={history.error ? [] : history.data?.items}
            expandable={{rowExpandable:r=>!!r.asset && (!!r.steps?.length || r.revision!=null || !!r.preparedExecutable),expandedRowRender:r=><RunReceipt run={r}/>}}
            pagination={{current:page,total:history.data?.total,pageSize:25,onChange:setPage,showSizeChanger:false}} columns={[
            {title:'目标',render:(_,r)=>r.asset?.name ?? '不可访问'},
            {title:'状态',render:(_,r)=>statusLabel(r)},
            {title:'结果',render:(_,r)=>reasons[r.reason] ?? '—'},
            {title:'开始时间',render:(_,r)=>new Date(r.startedAt).toLocaleString()},
            {title:'操作',render:(_,r)=><Space wrap><Button onClick={() => select(r.id)}>详情</Button>{actions(r)}</Space>}
        ]}/>
        <Drawer title="Windows 执行详情" open={!!selected} size={720} onClose={() => select(undefined)}
            extra={<Space><Button loading={detail.isFetching} onClick={() => void detail.refetch()}>刷新状态</Button><Button onClick={() => select(undefined)}>返回计划</Button></Space>}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" title={detail.error.message}/>
                : !run ? <Alert type="info" title="此计划中没有可查看的这条执行记录"/>
                : <Space orientation="vertical" size="middle" style={{width:'100%'}}>
                    {error && <Alert type="error" title={error}/>}
                    <Descriptions column={1} items={[
                        {key:'id',label:'执行 ID',children:<Typography.Text copyable>{run.id}</Typography.Text>},
                        {key:'plan',label:'发布计划',children:plan.name},
                        {key:'target',label:'目标资产',children:run.asset?.name ?? '不可访问'},
                        {key:'state',label:'执行状态',children:statusLabel(run)},
                        {key:'result',label:'执行结果',children:reasons[run.reason] ?? (run.reason || '—')},
                        {key:'started',label:'开始时间',children:new Date(run.startedAt).toLocaleString()},
                    ]}/>
                    {run.asset && <RunReceipt run={run}/>}
                    {actions(run)}
                </Space>}
        </Drawer>
    </Space>;
}
