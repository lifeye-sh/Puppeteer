import {useEffect, useRef, useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {useSearchParams} from 'react-router-dom';
import {Alert, Button, Select, Space, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type ReleasePlanDetail, type WindowsPlanCompatibility} from '@/api/project-release-api';
import PlanWindowsRunsPanel from './PlanWindowsRunsPanel';

export default function PlanWindowsCompatibilityPanel({projectId, plan, onPlanPrepared}: {projectId: string; plan: ReleasePlanDetail; onPlanPrepared: (id:string)=>void}) {
    const {account, capabilities} = useBackendRuntime();
    const [params, setParams] = useSearchParams();
    const linked = params.get('view') === 'releases' && params.get('planId') === plan.id;
    const selectedRun = linked && params.get('executionKind') === 'windows' ? params.get('execution') ?? undefined : undefined;
    const selectRun = (id?: string) => {
        const next = new URLSearchParams(params);
        if (id) {next.set('execution', id); next.set('executionKind', 'windows');}
        else {next.delete('execution'); next.delete('executionKind');}
        setParams(next);
    };
    const [assetId, setAssetId] = useState<string>();
    const [report, setReport] = useState<WindowsPlanCompatibility>();
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    const generation = useRef(0);
    const access = useQuery({queryKey: ['project-environment-access', account.id, projectId, plan.snapshot.environment.id], queryFn: () => projectReleaseApi.environmentAccess(projectId, plan.snapshot.environment.id), refetchInterval: 15000});
    useEffect(() => {
        generation.current++;
        setAssetId(undefined); setReport(undefined); setError(''); setBusy(false);
        return () => {generation.current++;};
    }, [account.id, projectId, plan.id, plan.snapshotSha256, plan.configurationChanged]);
    const canCheck = access.data?.deploy && !access.error;
    const check = async () => {
        if (!assetId || !canCheck) return;
        const current = ++generation.current;
        setBusy(true); setError(''); setReport(undefined);
        try {
            const result = await projectReleaseApi.windowsPlanCompatibility(projectId, plan.id, assetId, plan.snapshotSha256);
            if (current === generation.current) setReport(result);
        } catch (cause) {
            if (current === generation.current) setError((cause as Error).message);
        } finally {
            if (current === generation.current) setBusy(false);
        }
    };
    return <Space orientation="vertical" style={{width: '100%', marginBlock: 16}}>
        <Typography.Title level={5}>Windows 服务计划检查</Typography.Title>
        <Alert type="info" showIcon title="检查固定配置与 Agent 公告能力"
            description="选择计划中的资产，检查包装器、服务账号和目标目录。发布时会重新核验审批、资产授权和 Agent 绑定。"/>
        {(error || access.error) && <Alert type="error" title={error || access.error?.message}/>}
        {!access.isPending && !access.error && !access.data?.deploy && <Typography.Text type="secondary">需要此环境的部署权限才能检查。</Typography.Text>}
        <Space wrap>
            <Select style={{minWidth: 240}} placeholder="选择计划中的目标资产" value={assetId} disabled={!canCheck || busy}
                options={plan.targets.filter(t => t.asset).map(t => ({value: t.asset!.id, label: t.asset!.name}))}
                onChange={value => {setAssetId(value); setReport(undefined); setError('');}}/>
            <Button onClick={() => void check()} loading={busy} disabled={!canCheck || !assetId}>检查计划兼容性</Button>
        </Space>
        {report && canCheck && <>
            <Typography.Text>{report.compatible ? '配置与公告能力匹配，尚未发布' : '发现不匹配项'} · {new Date(report.checkedAt).toLocaleString()}</Typography.Text>
            <Table pagination={false} rowKey="code" size="small" dataSource={report.checks} columns={[
                {title: '状态', width: 100, render: (_, item) => <Tag color={item.passed ? 'green' : 'orange'}>{item.passed ? '通过' : '待处理'}</Tag>},
                {title: '检查说明', dataIndex: 'message'},
            ]}/>
        </>}
        {capabilities.features['projects.windows-service-runs']?.state === 'available'
            ? <PlanWindowsRunsPanel key={[account.id,projectId,plan.id,plan.snapshotSha256].join('/')} projectId={projectId} plan={plan}
                selectedRun={selectedRun} onSelectRun={linked ? selectRun : undefined}
                onPlanPrepared={onPlanPrepared} assetId={assetId} compatible={!!(canCheck && report?.compatible)}/>
            : selectedRun && <Alert type="info" title="当前服务未启用 Windows 执行记录" action={<Button onClick={() => selectRun()}>返回计划</Button>}/>}
    </Space>;
}
