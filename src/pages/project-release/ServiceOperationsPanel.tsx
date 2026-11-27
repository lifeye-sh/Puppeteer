import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Popconfirm, Space, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ServiceOperation} from '@/api/project-release-api';

const actions = {start: '启动', stop: '停止', restart: '重启'};
const states = {queued: '等待执行', running: '执行中', succeeded: '完成', failed: '健康检查失败', cancelled: '已取消', unknown: '结果待核对'};
export default function ServiceOperationsPanel({projectId, runId, canCreate}: {projectId: string; runId: string; canCreate: boolean}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const [opened, setOpened] = useState(false);
    const [page, setPage] = useState(1);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const pending = useRef<{action: ServiceOperation['action']; idempotencyKey: string} | null>(null);
    const key = ['project-service-operations', account.id, projectId, runId];
    const history = useQuery({queryKey: [...key, page], queryFn: () => projectReleaseApi.serviceOperations(projectId, runId, page), enabled: opened, retry: false, gcTime: 0, refetchInterval: opened ? 5000 : false});
    const refresh = () => Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: ['project-service-runtime', account.id, projectId, runId]}), client.invalidateQueries({queryKey: ['project-service-run', account.id, projectId]}), client.invalidateQueries({queryKey: ['project-service-runs', account.id, projectId]})]);
    const mutate = async (fn: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await fn();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const create = (action: ServiceOperation['action']) => mutate(async () => {
        if (!pending.current || pending.current.action !== action) pending.current = {action, idempotencyKey: crypto.randomUUID()};
        const op = await projectReleaseApi.createServiceOperation(projectId, runId, pending.current);
        pending.current = null; setPage(1);
        await projectReleaseApi.serviceOperationAction(projectId, op.id, 'start');
    });
    return <section style={{marginBlock: 16}}>
        <Typography.Title level={5}>服务启停</Typography.Title>
        <Typography.Paragraph type="secondary">控制当前已安装的服务。启动、重启后验证健康；停止可能中断业务。操作结果单独记录，开机启动设置保持当前值。</Typography.Paragraph>
        <Button onClick={() => opened ? void history.refetch() : setOpened(true)} loading={history.isFetching}>{opened ? '刷新操作记录' : '查看服务操作'}</Button>
        {(error || history.error) && <Alert type="error" title={error || history.error?.message}/>}
        {opened && history.data && !history.error && <>
            <Space style={{marginBlock: 12}}>{(Object.keys(actions) as ServiceOperation['action'][]).map(action => <Popconfirm key={action} title={'确认'+actions[action]+'此服务？'} description={action === 'start' ? '使用当前安装版本及其固定环境启动服务。' : '此操作可能中断正在处理的请求。'} onConfirm={() => create(action)}><Button danger={action !== 'start'} disabled={!canCreate || busy}>{actions[action]}</Button></Popconfirm>)}</Space>
            <Table<ServiceOperation> size="small" rowKey="id" dataSource={history.data.items} pagination={{current: page, pageSize: 25, total: history.data.total, showSizeChanger: false, onChange: setPage}} columns={[
                {title: '动作', render: (_, r) => actions[r.action]},
                {title: '结果', render: (_, r) => <Tag color={r.state === 'unknown' ? 'orange' : undefined}>{r.reason === 'not_received_verified' ? '未送达已核实' : r.reason === 'interrupted_verified' ? '中断已核实' : states[r.state]}</Tag>},
                {title: '时间', render: (_, r) => new Date(r.createdAt).toLocaleString()},
                {title: '操作', render: (_, r) => <Space wrap>
                    {r.canStart && <Popconfirm title="执行此服务操作？" onConfirm={() => mutate(() => projectReleaseApi.serviceOperationAction(projectId, r.id, 'start'))}><Button disabled={busy}>执行</Button></Popconfirm>}
                    {r.canCancel && <Popconfirm title="取消后续执行？" description="已经执行的动作不会自动撤销；已发送任务将保留为待核对。" onConfirm={() => mutate(() => projectReleaseApi.serviceOperationAction(projectId, r.id, 'cancel'))}><Button danger>取消</Button></Popconfirm>}
                    {r.canResolve && <Popconfirm title="核实并结束中断操作？" description="原执行租约已过期。确认当前安装完整且服务无未结束任务后，将原操作记为中断失败并释放资产；不会再次启动或停止服务。" onConfirm={() => mutate(() => projectReleaseApi.serviceOperationAction(projectId, r.id, 'resolve-interrupted'))}><Button disabled={busy}>结束中断操作</Button></Popconfirm>}
                    {r.canReconcile && <Button disabled={busy} onClick={() => mutate(() => projectReleaseApi.serviceOperationAction(projectId, r.id, 'reconcile'))}>核对结果</Button>}
                </Space>},
            ]}/>
            {history.data.items.some(r => r.state === 'unknown') && <Alert type="warning" title="存在未确认操作，目标资产仍被占用" description="核对结果会检查 Agent 中已落盘的最终记录，不会重复启停服务。"/>}
        </>}
    </section>;
}
