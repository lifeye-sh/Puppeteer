import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Input, Popconfirm, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type DeploymentUnit, type TargetAsset, type UnitTarget} from '@/api/project-release-api';

export default function ProjectTargetsPanel({projectId, unit, onClose}: {projectId: string; unit: DeploymentUnit; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const [page, setPage] = useState(1);
    const [search, setSearch] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const key = ['project-release-targets', account.id, projectId, unit.id];
    const targets = useQuery({queryKey: key, queryFn: () => projectReleaseApi.targets(projectId, unit.id), retry: false, refetchInterval: 15000});
    const candidates = useQuery({queryKey: ['project-release-target-assets', account.id, projectId, page, search],
        queryFn: () => projectReleaseApi.targetAssets(projectId, page, search), enabled: !!targets.data && !targets.data.archived, retry: false, refetchInterval: 15000});
    const data = targets.data;
    const locked = busy || !data || !data.canEdit || !!targets.error;
    const refresh = () => Promise.all([
        client.invalidateQueries({queryKey: key}),
        client.invalidateQueries({queryKey: ['project-release-target-assets', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-configuration', account.id, projectId]}),
        client.invalidateQueries({queryKey: ['project-release-projects', account.id]}),
    ]);
    const mutate = async (operation: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await operation();} catch (cause) {setError((cause as Error).message);}
        finally {await refresh(); setBusy(false);}
    };
    const bound = new Set(data?.items.flatMap(item => item.asset ? [item.asset.id] : []));
    return <ProjectWorkspacePanel title={`${unit.name} · 目标资产`} open onClose={() => {if (!busy) onClose();}} size={960} closable={!busy} maskClosable={!busy}>
        <Alert type="info" showIcon title="关联资产并检查当前授权。系统、架构、运行时和执行通道仍待验证，当前不能部署。" style={{marginBottom: 16}}/>
        <Button onClick={() => void refresh()} loading={targets.isFetching} style={{marginBottom: 16}}>重新检查</Button>
        {error && <Alert type="error" showIcon title={error} style={{marginBottom: 16}}/>}
        {targets.isPending ? <Spin/> : targets.error || !data ? <Alert type="error" title={targets.error?.message ?? '无法读取目标资产'}/> : <>
            {data.archived && <Alert type="warning" title="项目已归档，资产关联仅可查看。"/>}
            <Typography.Title level={4}>已关联资产（{data.items.length}/100）</Typography.Title>
            <Typography.Paragraph type="secondary">检查时间：{new Date(data.checkedAt).toLocaleString()}。展开记录查看检查项；授权变化后会重新检查。</Typography.Paragraph>
            <Table<UnitTarget> rowKey="id" dataSource={data.items} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 650}} columns={[
                {title: '资产', render: (_, row) => row.asset?.name ?? '资产不可访问'},
                {title: '地址', render: (_, row) => row.asset?.host ?? '—'},
                {title: '协议', render: (_, row) => row.asset?.protocol.toUpperCase() ?? '—'},
                {title: '部署检查', render: () => <Tag color="orange">未就绪</Tag>},
                {title: '操作', render: (_, row) => <Popconfirm title="解除资产关联？" description="仅移除关联，不会停止或删除远端应用。"
                    onConfirm={() => mutate(() => projectReleaseApi.unbindTarget(projectId, unit.id, row.id, data.unitVersion))}>
                    <Button danger disabled={locked}>解除关联</Button>
                </Popconfirm>},
            ]} expandable={{expandedRowRender: row => <Space orientation="vertical">{row.checks.map(check => <div key={check.code}>
                <Tag color={check.status === 'passed' ? 'green' : check.status === 'blocked' ? 'red' : 'default'}>{check.status === 'passed' ? '通过' : check.status === 'blocked' ? '阻断' : '待验证'}</Tag>{check.message}
            </div>)}</Space>}}/>
            {data.canEdit && <>
                <Typography.Title level={4}>选择资产</Typography.Title>
                <Typography.Paragraph type="secondary">仅列出当前授权且启用的资产；关联时还会检查访问策略。关联不会授予部署执行权限。</Typography.Paragraph>
                <Input.Search aria-label="搜索目标资产" placeholder="按名称或地址搜索" allowClear onSearch={value => {setSearch(value); setPage(1);}} style={{marginBottom: 12}}/>
                {candidates.error ? <Alert type="error" title={candidates.error.message}/> : <Table<TargetAsset> rowKey="id" loading={candidates.isFetching} dataSource={candidates.data?.items ?? []}
                    pagination={{current: page, pageSize: 10, total: candidates.data?.total ?? 0, showSizeChanger: false, onChange: setPage}} scroll={{x: 650}} columns={[
                        {title: '名称', dataIndex: 'name'}, {title: '地址', dataIndex: 'host'}, {title: '协议', dataIndex: 'protocol'},
                        {title: '操作', render: (_, asset) => <Button disabled={locked || bound.has(asset.id) || data.items.length >= 100}
                            onClick={() => void mutate(() => projectReleaseApi.bindTarget(projectId, unit.id, asset.id, data.unitVersion))}>{bound.has(asset.id) ? '已关联' : '关联资产'}</Button>},
                    ]}/>}
            </>}
        </>}
    </ProjectWorkspacePanel>;
}
