import {useRef, useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Drawer, Input, Popconfirm, Space, Table, Tag, Typography} from 'antd';
import {projectReleaseApi, type ProjectSource, type ProjectBuild} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import ProjectWorkspacePanel, {ProjectPanelHost} from './ProjectWorkspacePanel';

const labels: Record<ProjectBuild['state'], string> = {submitting: '提交中，等待核实', queued: '排队中', running: '构建中', succeeded: '构建成功', failed: '构建失败', cancelled: '已取消', unknown: '结果未知', rejected: '构建平台拒绝提交'};
const terminal = (run: ProjectBuild) => ['succeeded', 'failed', 'cancelled', 'rejected'].includes(run.state);
export default function ProjectBuildsPanel({projectId, source, canStart, onClose, onImport, inline=false}: {projectId: string; source: ProjectSource; canStart: boolean; onClose: () => void; onImport: (run: ProjectBuild) => void; inline?: boolean}) {
    const {account} = useBackendRuntime();
    const cache = useQueryClient();
    const key = ['project-release-builds', account.id, projectId, source.id];
    const [page, setPage] = useState(1);
    const query = useQuery({queryKey: [...key, page], queryFn: () => projectReleaseApi.builds(projectId, source.id, page), retry: false, refetchInterval: 5000});
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [log, setLog] = useState<{number: number; text: string; truncated: boolean}>();
    const github = source.kind === 'github';
    const [commit, setCommit] = useState('');
    const pending = useRef<{commit: string; key: string} | null>(null);
    const mutate = async (fn: () => Promise<unknown>) => {
        if (busy) return;
        setBusy(true); setError('');
        try {await fn();}
        catch (e) {setError((e as Error).message);}
        finally {await cache.invalidateQueries({queryKey: key}); setBusy(false);}
    };
    const start = () => mutate(async () => {
        if (!pending.current || pending.current.commit !== commit) pending.current = {commit, key: crypto.randomUUID()};
        await projectReleaseApi.startBuild(projectId, source.id, {sourceVersion: source.version, idempotencyKey: pending.current.key, ...(github ? {commitSha: commit} : {})});
        pending.current = null;
        setPage(1);
    });
    const denied = !query.data?.canManage || !!query.error;
    return <ProjectPanelHost.Provider value={inline}><ProjectWorkspacePanel open title={'构建 · '+source.name} size={1000} onClose={onClose}>
        <Alert type="info" showIcon title={github ? 'GitHub Actions 固定提交构建' : '运行来源中已绑定的 Jenkins 任务'} description={github ? '使用来源绑定的不可变工作流标签 '+source.workflowTag+'。GitHub 托管运行器签出指定提交，执行 .next-terminal/build.sh 并归档 dist/。' : '任务须声明 NT_RELEASE_REQUEST 字符串参数，用于关联本次请求。构建使用 Jenkins 配置的默认参数，成功后可选择归档制品导入。'}/>
        {error && <Alert type="error" title={error}/>}
        {query.error && <Alert type="error" title={query.error.message}/>}
        <Space style={{marginBlock: 16}}>
            {github && <Input aria-label="源码提交 SHA" placeholder="40 位源码提交 SHA" value={commit} disabled={busy} maxLength={40} onChange={e => setCommit(e.target.value.trim())}/>}
            <Popconfirm title="提交此构建？" description={github ? commit : source.job} onConfirm={start}>
                <Button type="primary" disabled={denied || !canStart || !source.enabled || busy || (github && !/^[0-9a-f]{40}$/.test(commit))}>手动构建</Button>
            </Popconfirm>
            <Button loading={query.isFetching} onClick={() => void query.refetch()}>刷新列表</Button>
        </Space>
        <Table<ProjectBuild> rowKey="id" dataSource={query.data?.items} loading={query.isPending} scroll={{x: 850}}
            pagination={{current: page, pageSize: 25, total: query.data?.total, showSizeChanger: false, onChange: setPage}} columns={[
                {title: '构建编号', render: (_, r) => r.number || '尚未分配'},
                ...(github ? [{title: '源码提交', dataIndex: 'commitSha', render: (sha: string) => <Typography.Text copyable={{text: sha}}>{sha.slice(0, 12)}</Typography.Text>}] : []),
                {title: '状态', render: (_, r) => <Space orientation="vertical" size={0}><Tag color={r.state === 'succeeded' ? 'green' : r.state === 'failed' ? 'red' : undefined}>{labels[r.state]}</Tag>{r.quarantined && <span>恢复后隔离</span>}{r.cancelAttempts > 0 && !terminal(r) && <span>已请求取消，等待核实</span>}</Space>},
                {title: '提交时间', render: (_, r) => new Date(r.createdAt).toLocaleString()},
                {title: '操作', render: (_, r) => <Space wrap>
                    <Button disabled={denied || busy || r.quarantined || terminal(r)} onClick={() => void mutate(() => projectReleaseApi.refreshBuild(projectId, r.id))}>核实状态</Button>
                    <Popconfirm title="请求取消此构建？" description="是否已停止以构建平台后续返回的状态为准。" onConfirm={() => mutate(() => projectReleaseApi.cancelBuild(projectId, r))}>
                        <Button disabled={denied || busy || r.quarantined || terminal(r) || r.cancelAttempts >= 10}>取消构建</Button>
                    </Popconfirm>
                    <Button disabled={denied || busy || r.quarantined || !r.number} onClick={() => void mutate(async () => {const value = await projectReleaseApi.buildLog(projectId, r.id); setLog({...value, number: r.number});})}>日志</Button>
                    {r.state === 'succeeded' && <Button disabled={!canStart || !source.enabled || busy || r.quarantined} onClick={() => onImport(r)}>导入制品</Button>}
                </Space>},
            ]}/>
        <Typography.Paragraph type="secondary">状态由后台只读核实。网络中断不会自动重新提交构建；结果未知时可核实状态。日志仅对项目维护者开放。</Typography.Paragraph>
        {log && <Drawer open title={'构建 #'+log.number+' 日志'} size={800} onClose={() => setLog(undefined)}>
            {log.truncated && <Alert type="info" title="日志已截断，完整内容请在构建平台查看。"/>}
            <pre style={{whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', fontSize: 12}}>{log.text}</pre>
        </Drawer>}
    </ProjectWorkspacePanel></ProjectPanelHost.Provider>;
}
