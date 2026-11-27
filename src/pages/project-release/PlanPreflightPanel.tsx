import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Collapse, Select, Space, Spin, Table, Tag, Typography} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type PreflightCheck, type PreflightReport, type ReleasePlanDetail} from '@/api/project-release-api';
import ArtifactPlatformReport from './ArtifactPlatformReport';

const labels = {passed: '通过', blocked: '阻断', unknown: '未验证'};
const colors = {passed: 'green', blocked: 'red', unknown: 'orange'};
const checkNames: Record<string, string> = {'snapshot': '快照完整性', configuration: '当前配置', 'version-binding': '固定版本引用', 'runtime-definition': '基础运行定义', variables: '变量定义', 'secret-versions': '固定密钥版本', 'artifact-content': '制品内容', 'artifact-platform': '制品平台证据', 'deployment-spec': '部署方案', approval: '审批', executor: '执行能力', access: '检查时资产授权', 'current-access': '当前资产授权', project: '项目状态', transport: '部署通道', platform: '主机平台', runtime: '主机运行环境', targets: '固定目标'};
function summary(report: PreflightReport): PreflightCheck['status'] {
    const checks = [...report.evidence.checks, ...report.evidence.targets.flatMap(t => t.checks)];
    if (checks.some(c => c.status === 'blocked')) return 'blocked';
    if (!checks.length || checks.some(c => c.status === 'unknown')) return 'unknown';
    return 'passed';
}
const summaryLabels = {passed: '检查项已通过', blocked: '存在阻断项', unknown: '有待核实项'};
const columns = [
    {title: '检查项', dataIndex: 'code', width: 135, render: (v: string) => checkNames[v] ?? v},
    {title: '结果', dataIndex: 'status', width: 85, render: (v: PreflightCheck['status']) => <Tag color={colors[v]}>{labels[v]}</Tag>},
    {title: '说明', dataIndex: 'message'},
];
export default function PlanPreflightPanel({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-preflight', account.id, projectId, plan.id];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.preflightReports(projectId, plan.id), retry: false, refetchInterval: 15000});
    const [selected, setSelected] = useState<string>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [open, setOpen] = useState<string[]>([]);
    const report = query.data?.items.find(r => r.id === selected) ?? query.data?.items[0];
    const run = async () => {
        setBusy(true); setError('');
        try {
            const result = await projectReleaseApi.runPreflight(projectId, plan.id, plan.snapshotSha256);
            setSelected(result.id); setOpen(['report']);
            await Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: ['project-release-plans', account.id, projectId]})]);
        } catch (cause) {setError((cause as Error).message);} finally {setBusy(false);}
    };
    return <section style={{marginBottom: 20}}>
        <Typography.Title level={5}>计划预检</Typography.Title>
        <Alert showIcon type="info" title="控制面检查" description="校验固定制品、配置与密钥，核对检查人的资产授权；不会连接资产。报告只记录检查时的情况，不授予执行权限。"/>
        <Space wrap style={{marginBlock: 12}}>
            <Button type="primary" loading={busy} disabled={busy || !query.data?.canRun || !plan.canEdit || !!query.error} onClick={() => void run()}>运行控制面预检</Button>
            <Button disabled={busy} loading={query.isFetching} onClick={() => void query.refetch()}>刷新报告</Button>
            <Typography.Text type="secondary">保留最近 {query.data?.maxCount ?? 10} 次 · 参考时效 5 分钟</Typography.Text>
        </Space>
        {(error || query.error) && <Alert type="error" style={{marginBottom: 12}} title={error || query.error?.message}/>}
        {query.isPending ? <Spin/> : !report ? <Typography.Paragraph type="secondary">尚无预检报告。</Typography.Paragraph> : <>
            <Select aria-label="预检历史" style={{width: '100%', marginBottom: 12}} value={report.id} onChange={id => {setSelected(id); setOpen(['report']);}} options={query.data?.items.map(r => ({value: r.id, label: `${new Date(r.checkedAt).toLocaleString()} · ${summaryLabels[summary(r)]}${r.expired ? ' · 已过期' : ''}${r.contextChanged ? ' · 项目已变化' : ''}${r.checkedByMe ? ' · 本人检查' : ' · 其他成员检查'}`}))}/>
            <Space wrap style={{marginBottom: 12}}><Tag color={colors[summary(report)]}>{summaryLabels[summary(report)]}</Tag>{report.expired && <Tag color="orange">已过期</Tag>}{report.contextChanged && <Tag color="orange">检查后项目已变化</Tag>}{!report.checkedByMe && <Tag>授权结果属于其他检查人</Tag>}</Space>
            <Typography.Paragraph type="secondary">检查于 {new Date(report.checkedAt).toLocaleString()}，参考时效截止 {new Date(report.expiresAt).toLocaleString()}。读取历史报告不会重新校验文件、密钥或主机状态。</Typography.Paragraph>
            {report.redacted && <Alert type="warning" title="部分资产当前不可访问，其历史目标检查与身份信息已隐藏。" style={{marginBottom: 12}}/>}
            <Collapse activeKey={open} onChange={keys => setOpen(Array.isArray(keys) ? keys : [keys])} items={[{key: 'report', label: '查看检查明细', children: <>
                <Typography.Paragraph copyable={{text: report.snapshotSha256}} style={{overflowWrap: 'anywhere'}}>计划快照 SHA-256：{report.snapshotSha256}</Typography.Paragraph>
                <Table<PreflightCheck> size="small" rowKey="code" dataSource={report.evidence.checks} columns={columns} pagination={false} scroll={{x: 600}}/>
                {report.evidence.targets.map((target, index) => {
                    const asset = report.currentTargets.find(t => t.bindingId === target.bindingId)?.asset;
                    return <div key={target.bindingId} style={{marginTop: 16}}><Typography.Title level={5}>目标 {index + 1} · {asset?.name ?? '不可访问'}</Typography.Title><Table<PreflightCheck> size="small" rowKey="code" dataSource={target.checks} columns={columns} pagination={false} scroll={{x: 600}}/></div>;
                })}
                {report.evidence.platformReport && <ArtifactPlatformReport report={report.evidence.platformReport} detailed/>}
            </>}]} />
        </>}
    </section>;
}
