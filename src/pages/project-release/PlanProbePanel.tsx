import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Popconfirm, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ProbeRun, type ReleasePlanDetail} from '@/api/project-release-api';
import ProbeReconciliation from './ProbeReconciliation';
import ProbeEventTimeline from './ProbeEventTimeline';

const labels: Record<ProbeRun['state'], string> = {queued: '待开始', running: '探测中', succeeded: '探测完成', failed: '探测失败', cancelled: '已取消', unknown: '结果未知'};
const reasons: Record<string, string> = {cancelled_before_dispatch: '发送前取消', cancel_requested_after_dispatch: '发送后请求取消，无法确认远端结果', queue_expired: '等待开始已过期', dispatch_result_unknown: '通信中断或执行期限已过，无法确认远端结果', restored_requires_review: '备份恢复后需要人工核对'};
const time = (value: string | null) => value ? new Date(value).toLocaleString() : '—';

export default function PlanProbePanel({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account, capabilities} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-probe-runs', account.id, projectId, plan.id];
    const [page, setPage] = useState(1);
    const [assetId, setAssetId] = useState<string>();
    const [selected, setSelected] = useState<string>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    // Keep the same intent after an ambiguous create response; never auto-dispatch.
    const pending = useRef<{idempotencyKey: string; snapshotSha256: string; assetId: string} | null>(null);
    const history = useQuery({queryKey: [...key, page], queryFn: () => projectReleaseApi.probeRuns(projectId, plan.id, page), retry: false, refetchInterval: 5000});
    const detailKey = ['project-probe-run', account.id, projectId];
    const detail = useQuery({queryKey: [...detailKey, selected], queryFn: () => projectReleaseApi.probeRun(projectId, selected!), enabled: !!selected, retry: false, refetchInterval: 5000});
    const refresh = () => Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: detailKey})]);
    const create = async () => {
        if (!assetId || busy) return;
        if (!pending.current || pending.current.assetId !== assetId) pending.current = {assetId, snapshotSha256: plan.snapshotSha256, idempotencyKey: crypto.randomUUID()};
        setBusy(true); setError('');
        try {const r = await projectReleaseApi.createProbeRun(projectId, plan.id, pending.current); pending.current = null; setSelected(r.id); setPage(1);}
        catch (cause) {setError(`${(cause as Error).message}。请先刷新历史确认；再次创建同一目标会复用本次请求标识。`);}
        finally {await refresh(); setBusy(false);}
    };
    const act = async (run: ProbeRun, action: 'start' | 'cancel') => {
        if (busy) return;
        setBusy(true); setError('');
        try {if (action === 'start') await projectReleaseApi.startProbeRun(projectId, run.id); else await projectReleaseApi.cancelProbeRun(projectId, run.id);}
        catch (cause) {setError(`${(cause as Error).message}。请查看最新运行状态；系统不会自动重发。`);}
        finally {await refresh(); setBusy(false);}
    };
    const actions = (run: ProbeRun) => <Space wrap>
        <Button disabled={busy || !run.canStart || !plan.canEdit || plan.configurationChanged || !!history.error || !!detail.error} onClick={() => void act(run, 'start')}>开始探测</Button>
        <Popconfirm title={run.state === 'running' ? '停止等待探测结果？' : '取消待开始的探测？'} description={run.state === 'running' ? '记录将转为结果未知并保留资产占用；这不代表远端已停止。' : '未发送的记录将取消并释放资产占用。'} onConfirm={() => act(run, 'cancel')}>
            <Button danger disabled={busy || !run.canCancel || !!history.error || !!detail.error}>{run.state === 'running' ? '停止等待' : '取消探测'}</Button>
        </Popconfirm>
    </Space>;
    const run = detail.data;
    return <section style={{marginBlock: 16}}>
        <Typography.Title level={5}>主机只读探测</Typography.Title>
        <Alert showIcon type="info" title="通过已绑定的 Agent 读取主机信息" description="检查操作系统、架构、服务管理器及 Windows IIS 管理模块。创建后需手动开始，不安装环境、不部署程序。探测完成不代表满足部署条件；Windows Agent 安装入口仍待完善。"/>
        <Space wrap style={{marginBlock: 12}}>
            <Select aria-label="探测目标资产" style={{minWidth: 240}} placeholder="选择一台计划目标资产" value={assetId} disabled={busy} onChange={setAssetId} options={plan.targets.flatMap(t => t.asset ? [{value: t.asset.id, label: `${t.asset.name} · ${t.asset.host}`}] : [])}/>
            <Button type="primary" disabled={busy || !assetId || !history.data?.canCreate || !plan.canEdit || plan.configurationChanged || !!history.error} onClick={() => void create()}>创建探测记录</Button>
            <Button loading={history.isFetching} onClick={() => void refresh()}>刷新探测</Button>
        </Space>
        {(error || history.error) && <Alert type="error" style={{marginBottom: 12}} title={error || history.error?.message}/>}
        {history.isPending ? <Spin/> : !history.error && <Table<ProbeRun> rowKey="id" size="small" dataSource={history.data?.items} scroll={{x: 650}} pagination={{current: page, pageSize: history.data?.pageSize ?? 25, total: history.data?.total ?? 0, showSizeChanger: false, onChange: setPage}} columns={[
            {title: '创建时间', dataIndex: 'createdAt', render: time},
            {title: '目标', render: (_, r) => r.asset?.name ?? '不可访问'},
            {title: '状态', render: (_, r) => <><Tag color={r.state === 'unknown' ? 'orange' : r.state === 'succeeded' ? 'green' : undefined}>{labels[r.state]}</Tag>{r.reconciledAt && <Tag>占用已解除</Tag>}</>},
            {title: '操作', render: (_, r) => <Button onClick={() => {setError(''); setSelected(r.id);}}>查看探测</Button>},
        ]}/>}
        <Drawer title="只读探测记录" open={!!selected} size={700} onClose={() => setSelected(undefined)}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" title={detail.error.message}/> : run && <>
                <Space style={{marginBottom: 16}}><Tag>{labels[run.state]}</Tag>{actions(run)}</Space>
                {run.state === 'unknown' && <Alert type="warning" showIcon title={run.reconciledAt ? '结果仍为未知，资产占用已人工解除' : '结果未知，资产占用仍保留'} description={run.reconciledAt ? '核对记录不代表探测成功或远端已停止。旧请求不会重发，旧回执不能覆盖原始结果。' : '不能自动重试或将取消当作远端停止。执行期限结束后，有当前资产权限的项目维护者可填写核对说明并解除这次只读探测占用。'} style={{marginBottom: 16}}/>}
                {run.state === 'unknown' && !run.reconciledAt && capabilities.features['projects.probe-reconciliation']?.state === 'available' && <div style={{marginBottom: 16}}><ProbeReconciliation key={run.id} projectId={projectId} run={run} disabled={busy || !!history.error || !!detail.error} onChange={refresh}/></div>}
                {run.redacted && <Alert type="warning" title="当前无权访问目标资产，资产信息及历史探测数据已隐藏。" style={{marginBottom: 16}}/>}
                {run.state === 'succeeded' && <Alert type="info" title="只读探测已完成；此结果不代表可以部署。" style={{marginBottom: 16}}/>}
                {error && <Alert type="error" title={error} style={{marginBottom: 16}}/>}
                <Descriptions column={1} items={[
                    {key: 'id', label: '运行 ID', children: run.id},
                    {key: 'asset', label: '目标资产', children: run.asset ? `${run.asset.name} · ${run.asset.host}` : '已隐藏'},
                    {key: 'sha', label: '计划摘要', children: <Typography.Text style={{overflowWrap: 'anywhere'}}>{run.snapshotSha256}</Typography.Text>},
                    {key: 'created', label: '创建时间', children: time(run.createdAt)}, {key: 'queue', label: '最晚开始时间', children: time(run.queueUntil)},
                    {key: 'start', label: '开始时间', children: time(run.startedAt)}, {key: 'deadline', label: '执行截止时间', children: time(run.deadline)}, {key: 'end', label: '记录结束时间', children: time(run.endedAt)},
                    ...(run.reconciledAt ? [{key: 'reconciled', label: '占用解除时间', children: time(run.reconciledAt)}, ...(run.reconciliationNote ? [{key: 'reviewer', label: '核对人', children: run.reconciledByMe ? '本人' : '其他项目成员'}, {key: 'note', label: '核对说明', children: <span style={{whiteSpace: 'pre-wrap', overflowWrap: 'anywhere'}}>{run.reconciliationNote}</span>}] : [])] : []),
                    ...(run.reason ? [{key: 'reason', label: '状态原因', children: reasons[run.reason] ?? run.reason}] : []),
                    ...(run.failureCode ? [{key: 'failure', label: '失败代码', children: run.failureCode}] : []),
                    ...(run.evidence ? [
                        {key: 'platform', label: '实际平台', children: `${run.evidence.platform.os} / ${run.evidence.platform.architecture}`},
                        {key: 'manager', label: '服务管理器', children: run.evidence.serviceManager === 'unavailable' ? '未发现可用管理器' : run.evidence.serviceManager},
                        ...(run.evidence.iisModulePresent !== undefined ? [{key: 'iis', label: 'IIS 管理模块', children: run.evidence.iisModulePresent ? '已发现' : '未发现'}] : []),
                    ] : []),
                ]}/>
                {capabilities.features['projects.probe-events']?.state === 'available' && <ProbeEventTimeline events={run.events}/>}
            </>}
        </Drawer>
    </section>;
}
