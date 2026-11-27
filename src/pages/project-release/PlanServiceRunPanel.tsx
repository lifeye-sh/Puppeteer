import {useRef, useState} from 'react';
import {useSearchParams} from 'react-router-dom';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Popconfirm, Select, Space, Spin, Table, Tag, Timeline, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type FileRunInput, type ReleasePlanDetail, type ServiceRun, type FileRollbackPreview, type ServicePreflight} from '@/api/project-release-api';
import Modal from '@/pages/backend/BackendFormModal';
import ServiceLogPanel from './ServiceLogPanel';
import ServiceRuntimePanel from './ServiceRuntimePanel';
import ServiceOperationsPanel from './ServiceOperationsPanel';

const labels: Record<ServiceRun['state'], string> = {queued: '待开始', running: '发布中', succeeded: '发布成功', failed: '发布失败', cancelled: '已取消', unknown: '结果未知'};
const reasons: Record<string, string> = {health_failed_stopped: '健康检查失败，候选服务已停止', health_failed_rolled_back: '健康检查失败，已恢复原版本', cancelled_before_dispatch: '发送前取消', cancel_requested_after_dispatch: '发送后取消，需要核对实际状态', queue_expired: '等待开始已过期', dispatch_result_unknown: '未取得有效执行回执', restored_requires_review: '恢复后需要核对'};
const steps: Record<string, string> = {verify_runtime_package: '复验已安装的运行时包', publish_candidate: '准备候选版本', stop_previous: '停止原服务', install_candidate: '安装服务定义', start_candidate: '启动候选服务', check_candidate: '健康检查', set_startup_policy: '设置自启动', stop_failed_candidate: '停止失败候选', restore_previous_definition: '恢复原服务定义', start_previous: '启动原服务', check_previous: '检查原服务', restore_startup_policy: '恢复自启动设置', disable_failed_candidate: '关闭候选自启动'};
const time = (value: string | null) => value ? new Date(value).toLocaleString() : '—';
const checkLabels: Record<string, string> = {journal_revision: '执行记录与版本序号', service_account: '服务账号及 UID/GID', publication_directory: '发布目录归属与权限', artifact_paths: '制品入口和工作目录', runtime_executable: '运行时可执行文件', disk_capacity: '磁盘空间与挂载条件', installed_integrity: '当前版本及环境完整性', service_ownership: '受管服务归属及状态', state_directory: '持久化数据目录与管理器支持'};

export default function PlanServiceRunPanel({projectId, plan, onPlanPrepared, selectedRun}: {projectId: string; selectedRun?: string; plan: ReleasePlanDetail; onPlanPrepared?: (id: string) => void}) {
    const {account} = useBackendRuntime();
    const preparing = !!plan.snapshot.runtime?.deployment?.systemd?.environmentOnly;
    const stateLabel = (state: ServiceRun['state']) => preparing && state === 'succeeded' ? '运行时包已准备' : labels[state];
    const client = useQueryClient();
    const key = ['project-service-runs', account.id, projectId, plan.id];
    const detailKey = ['project-service-run', account.id, projectId];
    const [page, setPage] = useState(1);
    const [assetId, setAssetId] = useState<string>();
    const [reviewId, setReviewId] = useState<string>();
    const [localRun, setLocalRun] = useState<string>();
    const [params, setParams] = useSearchParams();
    const linked = params.get('view') === 'releases' && params.get('planId') === plan.id;
    const selected = linked ? selectedRun : localRun;
    const setSelected = (id?: string) => {
        if (!linked) {setLocalRun(id); return;}
        const next = new URLSearchParams(params);
        if (id) {next.set('execution', id); next.set('executionKind', 'systemd');}
        else {next.delete('execution'); next.delete('executionKind');}
        setParams(next);
    };
    const [busy, setBusy] = useState(false);
    const [cancelling, setCancelling] = useState(false);
    const [error, setError] = useState('');
    const [rollback, setRollback] = useState<FileRollbackPreview & {idempotencyKey: string}>();
    const [success, setSuccess] = useState('');
    const [preflight, setPreflight] = useState<ServicePreflight & {runId: string}>();
    const pending = useRef<FileRunInput | null>(null);
    const history = useQuery({queryKey: [...key, page], queryFn: () => projectReleaseApi.serviceRuns(projectId, plan.id, page), retry: false, refetchInterval: 5000});
    const detail = useQuery({queryKey: [...detailKey, selected], queryFn: () => projectReleaseApi.serviceRun(projectId, selected!), enabled: !!selected, retry: false, refetchInterval: 5000});
    const reviews = useQuery({queryKey: ['project-release-reviews', account.id, projectId, plan.id], queryFn: () => projectReleaseApi.planReviews(projectId, plan.id), retry: false, refetchInterval: 15000});
    const approvals = reviews.data?.items.filter(r => r.requesterId === account.id && r.state === 'approved' && !r.expired && !r.contextChanged) ?? [];
    const canPublish = history.data?.canCreate && !history.error && !!reviews.data && !reviews.error && !plan.configurationChanged && !!assetId && (!reviews.data.requireApproval || approvals.some(r => r.id === reviewId));
    const refresh = () => Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: detailKey}), client.invalidateQueries({queryKey: ['project-release-history', account.id, projectId]})]);
    const mutate = async (fn: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await fn();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const publish = () => {
        if (!canPublish || !assetId || busy) return;
        if (!pending.current || pending.current.assetId !== assetId || pending.current.reviewId !== (reviewId ?? '')) pending.current = {assetId, reviewId: reviewId ?? '', snapshotSha256: plan.snapshotSha256, idempotencyKey: crypto.randomUUID()};
        const input = pending.current;
        void mutate(async () => {
            const run = await projectReleaseApi.createServiceRun(projectId, plan.id, input);
            pending.current = null; setSelected(run.id); setPage(1); await refresh();
            await checkThenStart(run.id);
        });
    };
    const checkTarget = async (runId: string) => {
        const result = await projectReleaseApi.servicePreflight(projectId, runId);
        setPreflight({...result, runId}); setSelected(runId);
        return result;
    };
    const checkThenStart = async (runId: string) => {
        if ((await checkTarget(runId)).ready) await projectReleaseApi.startServiceRun(projectId, runId);
    };
    const actions = (run: ServiceRun) => <Space>
        {run.canPrepareRollback && <Button disabled={busy || !!history.error} onClick={() => mutate(async () => {setSuccess(''); const preview = await projectReleaseApi.serviceRollbackPreview(projectId, run.id); setRollback({...preview, idempotencyKey: crypto.randomUUID()});})}>准备版本回退</Button>}
        {run.canReconcile && <Button disabled={busy || !!history.error} onClick={() => mutate(() => projectReleaseApi.reconcileServiceRun(projectId, run.id))}>核实已完成结果</Button>}
        {run.canStart && <Button disabled={busy || !!history.error} onClick={() => mutate(() => checkTarget(run.id))}>检查目标</Button>}
        {run.canStart && <Popconfirm title={preparing ? "安装此运行时包？" : "开始服务发布？"} description={preparing ? "将 ZIP 安装到单元专用目录，复验完整性并返回运行时入口路径。" : "先检查目标条件，通过后替换托管服务并进行健康检查。"} onConfirm={() => mutate(() => checkThenStart(run.id))}><Button disabled={busy || !!history.error}>开始</Button></Popconfirm>}
        {run.canCancel && <Popconfirm title="取消此发布？" description="已发送的动作可能已经执行，取消后需要核对资产。" onConfirm={async () => {
            setCancelling(true); setError('');
            try {await projectReleaseApi.cancelServiceRun(projectId, run.id);} catch (cause) {setError((cause as Error).message);}
            finally {await refresh(); setCancelling(false);}
        }}><Button danger loading={cancelling} disabled={cancelling || !!history.error}>取消</Button></Popconfirm>}
    </Space>;
    const run = !detail.error && detail.data?.planId === plan.id ? detail.data : undefined;
    return <section style={{marginBottom: 24}}>
        <Typography.Title level={5}>{preparing ? '独立运行时包准备' : 'systemd 服务发布'}</Typography.Title>
        <Alert type="info" showIcon title={preparing ? "安装固定摘要的运行时包" : "发布固定制品并验证服务健康"}
            description={preparing ? "使用 Agent 本地授权的目录和账号。准备成功后复制版本专属路径，供应用配置使用。旧包保留供既有应用使用。" : "使用 Agent 本地授权的目录和非 root 运行账号；运行时需预先安装。按计划注入普通变量和固定版本密钥，变量值须为单行，每项最多 8 KiB、合计最多 64 KiB。健康检查失败时恢复原健康版本及对应环境；首次失败则停止候选服务。资源上限为 512 MiB、128 个任务和 1 核 CPU。"}/>
        {(error || history.error || reviews.error) && <Alert type="error" style={{marginBlock: 12}} title={error || history.error?.message || reviews.error?.message}/>}
        {success && <Alert type="success" title={success}/>}
        <Space wrap style={{marginBlock: 12}}>
            <Select style={{minWidth: 220}} value={assetId} disabled={busy || !history.data?.canCreate} placeholder="选择固定目标资产" onChange={setAssetId} options={plan.targets.filter(t => t.asset).map(t => ({value: t.asset!.id, label: t.asset!.name}))}/>
            <Select style={{minWidth: 220}} value={reviewId} disabled={busy || !history.data?.canCreate} allowClear placeholder={reviews.data?.requireApproval ? '选择本人的有效审批' : '审批（可选）'} onChange={setReviewId} options={approvals.map(r => ({value: r.id, label: time(r.createdAt)+' · '+r.reason}))}/>
            <Popconfirm title="发布服务到选定资产？" description={'发布目录：'+(plan.snapshot.runtime?.deployment?.directory ?? '未配置')} onConfirm={publish} disabled={!canPublish || busy}><Button type="primary" disabled={!canPublish || busy} loading={busy}>创建并发布</Button></Popconfirm>
            <Button loading={history.isFetching} onClick={() => void refresh()}>刷新运行</Button>
        </Space>
        <Table<ServiceRun> rowKey="id" loading={history.isPending} dataSource={history.data?.items} pagination={{current: page, total: history.data?.total, pageSize: 25, showSizeChanger: false, onChange: setPage}} columns={[
            {title: '目标', render: (_, r) => r.asset?.name ?? '不可访问'},
            {title: '状态', render: (_, r) => <Tag color={r.state === 'unknown' ? 'orange' : r.state === 'failed' ? 'red' : r.state === 'succeeded' ? 'green' : undefined}>{stateLabel(r.state)}</Tag>},
            {title: '结果说明', render: (_, r) => reasons[r.reason] ?? '—'}, {title: '创建时间', dataIndex: 'createdAt', render: time},
            {title: '操作', render: (_, r) => <Space><Button onClick={() => setSelected(r.id)}>详情</Button>{actions(r)}</Space>},
        ]}/>
        <Drawer title="服务发布详情" open={!!selected} onClose={() => setSelected(undefined)} size={640}>
            {detail.isPending && <Spin/>}{detail.error && <Alert type="error" title={detail.error.message}/>}
            {!detail.isPending && !detail.error && !run && <Alert type="warning" title="此计划没有这条执行记录"/>}
            {run && !detail.error && <>
                {run.state === 'unknown' && <Alert type="warning" title="结果尚未确认，资产仍被此任务占用" description="请核对服务和本地执行记录，系统不会自动重复发布。"/>}
                {actions(run)}
                {(run.retention === 'deferred' || run.retention === 'pending') && <Alert type="warning" title="应用发布已完成，旧版本清理尚未完成" description="当前版本和回退版本仍受保护。后续成功发布会继续处理已记录的清理任务。"/>}
                {preflight?.runId === run.id && <section style={{marginBlock: 16}}>
                    <Alert type={preflight.ready ? 'success' : 'warning'} title={preflight.ready ? '目标前置条件检查通过' : '目标条件不满足，尚未开始发布'} description={'检查时间：'+time(preflight.checkedAt)+'。执行前会重新检查；应用健康在启动后验证。'}/>
                    <Table rowKey="code" size="small" pagination={false} dataSource={preflight.checks} columns={[{title: '检查项', dataIndex: 'code', render: (code: string) => checkLabels[code] ?? code}, {title: '结果', dataIndex: 'passed', render: (passed: boolean) => <Tag color={passed ? 'green' : 'red'}>{passed ? '通过' : '未通过'}</Tag>}]}/>
                </section>}
                <Descriptions column={1} style={{marginBlock: 16}} items={[
                    {key: 'state', label: '状态', children: stateLabel(run.state)}, {key: 'reason', label: '结果说明', children: reasons[run.reason] ?? '—'},
                    {key: 'revision', label: '执行版本序号', children: run.revision ?? '—'},
                    {key: 'retention', label: '版本保留', children: run.retention === 'complete' ? '已按策略清理，保留当前及回退版本' : run.retention === 'pending' || run.retention === 'deferred' ? '等待继续清理' : '—'},
                    {key: 'current', label: preparing ? '运行时包 SHA-256' : '当前健康制品 SHA-256', children: <Typography.Text style={{overflowWrap: 'anywhere'}}>{run.currentArtifactSha256 || '—'}</Typography.Text>},
                    {key: 'start', label: '开始时间', children: time(run.startedAt)}, {key: 'end', label: '结束时间', children: time(run.endedAt)},
                ]}/>
                {run.preparedExecutable && <Typography.Paragraph>固定运行时入口 <Typography.Text copyable>{run.preparedExecutable}</Typography.Text></Typography.Paragraph>}
                <Typography.Title level={5}>执行步骤</Typography.Title>
                <Timeline items={(run.steps ?? []).map(s => ({color: s.state === 'failed' ? 'red' : 'green', content: (steps[s.name] ?? s.name)+' · '+(s.state === 'failed' ? '失败' : '完成')+' · '+time(s.finishedAt)}))}/>
                <Typography.Title level={5}>任务记录</Typography.Title>
                <Timeline items={run.events.map(e => ({content: time(e.createdAt)+' · '+(labels[e.toState as ServiceRun['state']] ?? e.toState)}))}/>
                {run.canReadLogs && <ServiceLogPanel key={'logs:'+run.id} projectId={projectId} runId={run.id}/>}
                {run.canManageService && <ServiceOperationsPanel key={'operations:'+run.id} projectId={projectId} runId={run.id} canCreate={run.canReadRuntime && !!run.currentArtifactSha256}/>}
                {run.canReadRuntime && <ServiceRuntimePanel key={'runtime:'+run.id} projectId={projectId} runId={run.id}/>}
            </>}
        </Drawer>
        <Modal title="生成服务制品回退计划" okText="生成计划" open={!!rollback} confirmLoading={busy} onCancel={() => !busy && setRollback(undefined)} cancelButtonProps={{disabled: busy}} onOk={() => rollback && mutate(async () => {
            const next = await projectReleaseApi.prepareServiceRollback(projectId, rollback.runId, {unitVersion: rollback.unitVersion, idempotencyKey: rollback.idempotencyKey});
            await Promise.all([client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}), client.invalidateQueries({queryKey: ['project-release-plans', account.id, projectId]}), client.invalidateQueries({queryKey: ['project-release-unit-artifact', account.id, projectId]})]);
            setRollback(undefined); setSelected(undefined); setSuccess('已生成回退计划，请核对当前运行配置并审批后发布。'); onPlanPrepared?.(next.id);
        })}>
            {error && <Alert type="error" title={error}/>}
            <Alert type="info" title="使用历史健康制品和当前配置生成新计划" description="生成计划会更新部署单元的制品引用，保留当前运行参数和健康检查；此操作不会停止或替换资产上的服务。"/>
            {rollback && <Descriptions column={1} style={{marginTop: 16}} items={[
                {key: 'revision', label: '执行版本序号', children: '当前 '+rollback.currentRevision+' → 历史 '+rollback.sourceRevision+' 的制品'},
                {key: 'version', label: '目标制品版本', children: rollback.artifactVersion},
                {key: 'sha', label: 'SHA-256', children: <Typography.Text style={{overflowWrap: 'anywhere'}}>{rollback.artifactSha256}</Typography.Text>},
            ]}/>}
        </Modal>
    </section>;
}
