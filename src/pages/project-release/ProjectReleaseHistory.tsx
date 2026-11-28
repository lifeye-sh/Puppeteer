import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Descriptions, Drawer, Empty, Space, Spin, Table, Tag} from 'antd';
import {Link, useSearchParams} from 'react-router-dom';
import requests from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

interface Execution {
    id: string;
    kind: 'file' | 'systemd' | 'windows';
    planId: string;
    planName: string;
    unitId: string;
    unitName: string;
    component: string;
    environment: string;
    version: string;
    mode: string;
    state: string;
    activity?: string;
    assetName?: string;
    createdAt: string;
}

const states: Record<string, [string, string]> = {
    queued: ['排队中', 'default'], running: ['执行中', 'processing'], succeeded: ['成功', 'success'],
    failed: ['失败', 'error'], cancelled: ['已取消', 'default'], unknown: ['待核实', 'warning'],
};

function status(value: string) {
    const [label, color] = states[value] ?? ['待核实', 'warning'];
    return <Tag color={color}>{label}</Tag>;
}

function activity(row: Execution) {
    if (row.activity === 'runtime') return '准备运行时包';
    if (row.activity === 'preparation') return 'Windows 服务准备';
    return row.activity ? '目标发布' : '目标任务';
}

function recordLink(projectId: string, row: Execution) {
    const query = new URLSearchParams({view: 'releases', tab: 'history', runKind: row.kind, runId: row.id});
    return '/projects/' + projectId + '?' + query;
}

export default function ProjectReleaseHistory({projectId, compact = false}: {projectId: string; compact?: boolean}) {
    const {account} = useBackendRuntime();
    const [params, setParams] = useSearchParams();
    const [page, setPage] = useState(1);
    const runId = compact ? null : params.get('runId');
    const kind = params.get('runKind');
    const key = ['project-release-history', account.id, projectId];
    const fetchHistory = (filters: URLSearchParams) => requests.get<{items: Execution[]; hasNext: boolean}>(
        '/projects/' + projectId + '/release-history?' + filters, {errorMode: 'local'});
    const list = useQuery({queryKey: [...key, page, compact], retry: false, refetchInterval: 15000,
        queryFn: () => fetchHistory(new URLSearchParams({page: String(page), size: compact ? '5' : '25'}))});
    const detail = useQuery({queryKey: [...key, 'record', kind, runId], enabled: !!runId, retry: false, refetchInterval: 10000,
        queryFn: () => fetchHistory(new URLSearchParams({kind: kind ?? '', runId: runId!}))});
    const record = detail.error ? undefined : detail.data?.items[0];
    return <>
        {list.error ? <Alert showIcon type="error" title="读取发布记录失败" description={list.error.message}
            action={<Button onClick={() => void list.refetch()}>重试</Button>}/> :
        <Table<Execution> rowKey={r => r.kind + r.id} size="small" loading={list.isPending} pagination={false}
            dataSource={list.data?.items} scroll={{x: compact ? 570 : 730}} locale={{emptyText: <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有目标执行记录"/>}}
            columns={[
                {title: '计划 / 版本', render: (_, r) => <><Link to={recordLink(projectId, r)}>{r.planName}</Link><div>{r.version}</div></>},
                {title: '环境 / 目标', render: (_, r) => <>{r.environment}<div>{r.assetName ?? '目标不可见'}</div></>},
                ...(!compact ? [{title: '任务', render: (_: unknown, r: Execution) => activity(r)}] : []),
                {title: '执行结果', render: (_, r) => status(r.state)},
                {title: '发起时间', render: (_, r) => new Date(r.createdAt).toLocaleString()},
            ]}/>}
        {compact && list.data?.items.length ? <Link to={'/projects/' + projectId + '?view=releases&tab=history'}>查看全部发布记录</Link> : null}
        {!compact && (page > 1 || list.data?.hasNext) && <Space style={{marginTop: 12}}>
            <Button disabled={page <= 1} onClick={() => setPage(page - 1)}>上一页</Button><span>第 {page} 页</span>
            <Button disabled={!list.data?.hasNext} onClick={() => setPage(page + 1)}>下一页</Button></Space>}
        <Drawer title="执行记录" size={540} open={!!runId} onClose={() => setParams({view: 'releases', tab: 'history'})}>
            {detail.isPending ? <Spin/> : detail.error ? <Alert type="error" showIcon title={detail.error.message}/> :
            record ? <><Descriptions column={1} items={[
                {key: 'plan', label: '固定计划', children: record.planName}, {key: 'version', label: '版本组合', children: record.version},
                {key: 'component', label: '组件', children: record.component}, {key: 'unit', label: '部署单元', children: record.unitName},
                {key: 'environment', label: '环境', children: record.environment}, {key: 'asset', label: '本次目标', children: record.assetName ?? '目标不可见'},
                {key: 'task', label: '任务', children: activity(record)}, {key: 'state', label: '该目标的结果', children: status(record.state)},
                {key: 'time', label: '发起时间', children: new Date(record.createdAt).toLocaleString()},
                {key: 'id', label: '执行编号', children: record.id},
            ]}/><Link to={'?'+new URLSearchParams({view: 'releases', unitId: record.unitId, planId: record.planId, execution: record.id, executionKind: record.kind})}>
                {record.kind === 'windows' ? '查看 Windows 执行详情与操作' : '查看执行时间线与操作'}</Link></> :
            <Empty description="当前项目中没有这条执行记录"/>}
        </Drawer>
    </>;
}
