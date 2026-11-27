import InstanceOperationsButton from './WindowsOperationsButton';
import {useRef, useState} from 'react';
import {useSearchParams} from 'react-router-dom';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Popconfirm, Select, Space, Spin, Table, Tag, Timeline, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';
import {projectReleaseApi, type FileRun, type FileRunInput, type ReleasePlanDetail, type FileRollbackPreview} from '@/api/project-release-api';

const fileLabels: Record<FileRun['state'], string> = {queued: '待开始', running: '发布中', succeeded: '文件已激活', failed:'发布失败（已恢复）', cancelled: '已取消', unknown: '结果未知'};
const reasons: Record<string, string> = {health_failed_removed:'首装健康检查失败，已确认还原初始状态', health_failed_rolled_back:'健康检查失败，已恢复并核验上一健康版本', cancelled_before_dispatch: '发送前取消', cancel_requested_after_dispatch: '发送后请求取消，需要核对实际结果', queue_expired: '等待开始已过期', dispatch_result_unknown: '未取得有效执行回执', restored_requires_review: '恢复后需要核对'};
const time = (value: string | null) => value ? new Date(value).toLocaleString() : '—';
export default function PlanFileRunPanel({projectId, plan, onPlanPrepared, selectedRun}: {projectId: string; selectedRun?: string; plan: ReleasePlanDetail; onPlanPrepared?: (id: string) => void}) {
    const {account, capabilities} = useBackendRuntime();
    const compose = plan.snapshot.unit.mode === 'docker-compose';
    const iis = plan.snapshot.unit.mode.startsWith('iis-');
    const publishName = iis ? 'IIS 站点发布' : compose ? 'Compose 发布' : '文件发布';
    const labels = iis ? {...fileLabels, succeeded: '站点健康检查通过'} : compose ? {...fileLabels, succeeded: '容器健康检查通过'} : fileLabels;
    const client = useQueryClient();
    const key = ['project-release-file-runs', account.id, projectId, plan.id];
    const detailKey = ['project-release-file-run', account.id, projectId];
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
        if (id) {next.set('execution', id); next.set('executionKind', 'file');}
        else {next.delete('execution'); next.delete('executionKind');}
        setParams(next);
    };
    const [busy, setBusy] = useState(false);
    const [cancelling, setCancelling] = useState(false);
    const [error, setError] = useState('');
    const [rollback, setRollback] = useState<FileRollbackPreview & {idempotencyKey: string}>();
    const [success, setSuccess] = useState('');
    const [observation, setObservation] = useState<{runId:string; text:string}>();
    const pending = useRef<FileRunInput | null>(null);
    const history = useQuery({queryKey: [...key, page], queryFn: () => projectReleaseApi.fileRuns(projectId, plan.id, page), retry: false, refetchInterval: 5000});
    const detail = useQuery({queryKey: [...detailKey, selected], queryFn: () => projectReleaseApi.fileRun(projectId, selected!), enabled: !!selected, retry: false, refetchInterval: 5000});
    const reviews = useQuery({queryKey: ['project-release-reviews', account.id, projectId, plan.id], queryFn: () => projectReleaseApi.planReviews(projectId, plan.id), retry: false, refetchInterval: 15000});
    const approvals = reviews.data?.items.filter(r => r.requesterId === account.id && r.state === 'approved' && !r.expired && !r.contextChanged) ?? [];
    const readOnly = !history.data?.canCreate || !!history.error || !reviews.data || !!reviews.error || plan.configurationChanged;
    const canPublish = !readOnly && !!assetId && (!reviews.data?.requireApproval || approvals.some(r => r.id === reviewId));
    const refresh = () => Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: detailKey}), client.invalidateQueries({queryKey: ['project-release-history', account.id, projectId]})]);
    const mutate = async (fn: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await fn();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const publish = () => {
        if (!canPublish || !assetId || busy) return;
        if (!pending.current || pending.current.assetId !== assetId || pending.current.reviewId !== (reviewId ?? '')) {
            pending.current = {assetId, reviewId: reviewId ?? '', snapshotSha256: plan.snapshotSha256, idempotencyKey: crypto.randomUUID()};
        }
        const input = pending.current;
        void mutate(async () => {
            const run = await projectReleaseApi.createFileRun(projectId, plan.id, input);
            pending.current = null; setSelected(run.id); setPage(1);
            await refresh();
            await projectReleaseApi.startFileRun(projectId, run.id);
        });
    };
    const actions = (run: FileRun) => <Space>
        {(run.canInspectIis || run.canInspectCompose) && <InstanceOperationsButton projectId={projectId} runId={run.id} canStart mode={iis?'iis':'compose'}/>}
        {(run.canInspectIis || run.canInspectCompose) && selected === run.id && <Button disabled={busy || !!history.error} onClick={() => mutate(async () => {
            setObservation(undefined);
            const result = await projectReleaseApi.fileRuntime(projectId, run.id, iis ? 'iis' : 'compose');
            const state = {healthy:iis ? '站点健康检查通过' : '容器健康检查通过', removed:'已核实初始状态已恢复', previous_healthy:'上一版本运行正常',stopped:'已停止',unhealthy:'健康检查未通过'}[result.state];
            setObservation({runId:run.id,text:time(result.observedAt)+' · '+state});
        })}>{iis ? '核实当前站点状态' : '核实当前容器状态'}</Button>}
        {run.canPrepareRollback && capabilities.features['projects.file-rollback']?.state === 'available' && <Button disabled={busy || !!history.error} onClick={() => mutate(async () => {setSuccess(''); const preview = await projectReleaseApi.fileRollbackPreview(projectId, run.id); setRollback({...preview, idempotencyKey: crypto.randomUUID()});})}>准备版本回退</Button>}
        {run.canReconcile && <Button disabled={busy || !!history.error} onClick={() => mutate(() => projectReleaseApi.reconcileFileRun(projectId, run.id))}>核实已完成结果</Button>}
        {run.canReconcile && capabilities.features['projects.file-activation-recovery']?.state === 'available' && <Popconfirm title="核实并补全发布记录？" description={iis ? '核对站点与应用池、目录权限、制品和 HTTP 健康状态。' : compose ? "核对容器归属、镜像、健康状态和已激活的制品，运行历史会记录本次确认时间。" : "核实当前目录及完整文件，并记录本次确认时间。"} onConfirm={() => mutate(() => projectReleaseApi.confirmFileActivation(projectId, run.id))}><Button disabled={busy || !!history.error}>{iis ? '确认已部署站点' : compose ? '确认已部署容器' : '确认已激活文件'}</Button></Popconfirm>}
        {run.canStart && <Popconfirm title={'开始'+publishName+'？'} description={iis ? '将在已登记站点切换内容、启动应用池并核验健康状态。' : compose ? "将按计划在目标主机创建或更新容器，并检查应用健康。" : "将固定制品传输并激活到该资产已授权的目录。"} onConfirm={() => mutate(() => projectReleaseApi.startFileRun(projectId, run.id))}><Button disabled={busy || !!history.error}>开始</Button></Popconfirm>}
        {run.canCancel && <Popconfirm title="取消此运行？" description="已发送的操作可能已经写入文件，取消后需要核对实际状态。" onConfirm={async () => {
            setCancelling(true); setError('');
            try {await projectReleaseApi.cancelFileRun(projectId, run.id);}
            catch (cause) {setError((cause as Error).message);}
            finally {await refresh(); setCancelling(false);}
        }}><Button danger loading={cancelling} disabled={cancelling || !!history.error}>取消</Button></Popconfirm>}
    </Space>;
    const run = !detail.error && detail.data?.planId === plan.id ? detail.data : undefined;
    return <section style={{marginBottom: 24}}>
        <Typography.Title level={5}>{publishName}</Typography.Title>
        <Alert type="info" showIcon title={iis ? "发布到已登记的 IIS 站点" : compose ? "部署固定镜像的 Compose 应用" : "将固定 ZIP 制品发布到已授权的 Linux 资产目录"}
            description={iis ? "站点、专属应用池、发布目录及绑定须与目标 Agent 登记值一致。发布后通过指定端口和路径检查站点健康。升级失败时恢复并核验上一版本。" : compose ? "ZIP 根目录需包含与计划一致的 compose-release.json。目标 Agent 需配置本地 Docker 并缓存固定镜像。各服务需通过镜像健康检查或计划指定的本机端口检查。" : "管理员需在 Agent 本地授权此项目、部署单元及同一发布目录。文件通过发布目录下的 current 路径访问；目录仅允许 Agent 系统账号读取，此模式不启动应用、替换变量或执行脚本。"}/>
        {compose && plan.snapshot.variables.length > 0 && <Alert type="warning" showIcon title="此环境包含变量，当前 Compose 执行器不支持注入，已阻止发布。"/>}
        {(error || history.error || reviews.error) && <Alert type="error" style={{marginBlock: 12}} title={error || history.error?.message || reviews.error?.message}/>}
        {success && <Alert type="success" title={success}/>}
        <Space wrap style={{marginBlock: 12}}>
            <Select style={{minWidth: 220}} value={assetId} disabled={busy || readOnly} placeholder="选择固定目标资产" onChange={setAssetId} options={plan.targets.filter(t => t.asset).map(t => ({value: t.asset!.id, label: t.asset!.name}))}/>
            <Select style={{minWidth: 220}} value={reviewId} disabled={busy || readOnly} allowClear placeholder={reviews.data?.requireApproval ? '选择本人的有效审批' : '审批（可选）'} onChange={setReviewId} options={approvals.map(r => ({value: r.id, label: time(r.createdAt)+' · '+r.reason}))}/>
            <Popconfirm title="发布到选定资产？" description={'发布目录：'+(plan.snapshot.runtime?.deployment?.directory ?? '尚未配置')} onConfirm={publish} disabled={!canPublish || busy}>
                <Button type="primary" disabled={!canPublish || busy} loading={busy}>创建并发布</Button>
            </Popconfirm>
            <Button loading={history.isFetching} onClick={() => void refresh()}>刷新运行</Button>
        </Space>
        <Table<FileRun> rowKey="id" loading={history.isPending} dataSource={history.data?.items} pagination={{current: page, total: history.data?.total, pageSize: 25, showSizeChanger: false, onChange: setPage}} columns={[
            {title: '目标', render: (_, r) => r.asset?.name ?? '不可访问'}, {title: '状态', render: (_, r) => <Tag color={r.state === 'unknown' ? 'orange' : r.state === 'succeeded' ? 'green' : undefined}>{labels[r.state]}</Tag>},
            {title: '创建时间', dataIndex: 'createdAt', render: time},
            {title: '操作', render: (_, r) => <Space><Button onClick={() => setSelected(r.id)}>详情</Button>{actions(r)}</Space>},
        ]}/>
        <Drawer title={publishName+'运行'} open={!!selected} size={750} onClose={() => setSelected(undefined)}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" title={detail.error.message}/> : !run ? <Alert type="warning" title="此计划没有这条执行记录"/> : <>
                <Space><Tag>{labels[run.state]}</Tag>{actions(run)}</Space>
                {(run.canInspectIis || run.canInspectCompose) && observation?.runId === run.id && <Alert showIcon type="info" title={observation.text}/>}
                {run.state === 'unknown' && <Alert style={{marginBlock: 12}} type="warning" showIcon title="资产占用保留，请核对实际部署版本" description={compose ? "可核实当前容器和制品。操作不会重新创建或启动容器，证据不足时保留占用。" : "此运行不会自动重试，后续冲突发布已被阻止。可读取 Agent 的成功记录并校验当前文件；证据不足时继续保留占用。"}/>}
                {run.redacted && <Alert style={{marginBlock: 12}} type="warning" title="当前没有资产权限，资产及回执信息已隐藏。"/>}
                <Descriptions style={{marginBlock: 16}} column={1} items={[
                    {key: 'id', label: '运行 ID', children: run.id}, {key: 'asset', label: '目标资产', children: run.asset?.name ?? '不可访问'},
                    {key: 'sha', label: '计划摘要', children: <Typography.Text style={{overflowWrap: 'anywhere'}}>{run.snapshotSha256}</Typography.Text>},
                    ...(run.currentArtifactSha256 ? [{key:'active', label:'已恢复的制品 SHA-256',children:<Typography.Text copyable>{run.currentArtifactSha256}</Typography.Text>}] : []),
                    {key: 'revision', label: '已确认版本序号', children: run.revision ?? '尚未确认'},
                    ...(run.retention ? [{key:'retention', label:'本地版本清理', children:run.retention === 'complete' ? '已按计划保留版本' : '已推迟，后续成功发布时重新检查'}] : []),
                    {key: 'confirmed', label: '中断后核实时间', children: time(run.confirmedAt ?? null)},
                    {key: 'start', label: '开始时间', children: time(run.startedAt)}, {key: 'deadline', label: '执行截止', children: time(run.deadline)}, {key: 'end', label: '记录结束', children: time(run.endedAt)},
                    {key: 'reason', label: '原因', children: reasons[run.reason] ?? (run.reason || '—')},
                ]}/>
                <Timeline items={run.events.map(e => ({content: time(e.createdAt)+' · '+(labels[e.toState as FileRun['state']] ?? e.toState)+(e.reason ? ' · '+(reasons[e.reason] ?? e.reason) : '')}))}/>
            </>}
        </Drawer>
        <Modal title={"生成"+publishName+"回退计划"} okText="生成计划" open={!!rollback} confirmLoading={busy} onCancel={() => !busy && setRollback(undefined)} cancelButtonProps={{disabled: busy}} onOk={() => rollback && mutate(async () => {
            const next = await projectReleaseApi.prepareFileRollback(projectId, rollback.runId, {unitVersion: rollback.unitVersion, idempotencyKey: rollback.idempotencyKey});
            await Promise.all([client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}), client.invalidateQueries({queryKey: ['project-release-plans', account.id, projectId]}), client.invalidateQueries({queryKey: ['project-release-unit-artifact', account.id, projectId]})]);
            setRollback(undefined); setSelected(undefined); setSuccess('已生成回退计划，请核对并按当前环境策略审批后发布。'); onPlanPrepared?.(next.id);
        })}>
            {error && <Alert type="error" title={error}/>}
            <Alert type="info" title={iis ? '恢复历史制品、站点配置和健康检查' : compose ? "恢复历史制品、容器定义和健康检查" : "恢复历史制品，使用当前环境配置"} description={iis ? '生成新的回退计划，包含历史制品、IIS 配置及健康检查。执行前需满足当前环境的审批策略。' : compose ? "将部署单元切换为历史镜像、命令、端口、资源限制和健康检查，并生成新计划。请核对新计划后按当前环境策略审批和发布。" : "会将部署单元的制品引用改为此历史制品，并生成新计划；当前发布目录、环境变量与权限策略保留。生成计划不会更改资产文件，需在新计划中审批并执行。"}/>
            {rollback && <Descriptions column={1} style={{marginTop: 16}} items={[
                {key: 'revision', label: '文件版本序号', children: '当前 '+rollback.currentRevision+' → 历史 '+rollback.sourceRevision+' 的制品'},
                {key: 'version', label: '目标制品版本', children: rollback.artifactVersion},
                {key: 'sha', label: 'SHA-256', children: <Typography.Text style={{overflowWrap: 'anywhere'}}>{rollback.artifactSha256}</Typography.Text>},
            ]}/>}
        </Modal>
    </section>;
}
