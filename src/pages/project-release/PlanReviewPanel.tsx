import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Input, Space, Table, Tag, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type PlanReview, type ReleasePlanDetail} from '@/api/project-release-api';

const labels = {pending: '待审批', approved: '已批准', rejected: '已拒绝', cancelled: '已撤销'};
export default function PlanReviewPanel({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const key = ['project-release-reviews', account.id, projectId, plan.id];
    const query = useQuery({queryKey: key, queryFn: () => projectReleaseApi.planReviews(projectId, plan.id), retry: false, refetchInterval: 15000});
    const [reason, setReason] = useState('');
    const [requestKey, setRequestKey] = useState(() => crypto.randomUUID());
    const [decision, setDecision] = useState<{review: PlanReview; action: 'approved' | 'rejected' | 'cancelled'}>();
    const [note, setNote] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const run = async (fn: () => Promise<unknown>) => {
        setBusy(true); setError('');
        try {await fn(); setDecision(undefined); await client.invalidateQueries({queryKey: key});}
        catch (cause) {setError((cause as Error).message); await query.refetch();}
        finally {setBusy(false);}
    };
    const open = (review: PlanReview, action: 'approved' | 'rejected' | 'cancelled') => {setDecision({review, action}); setNote(''); setError('');};
    const byteLength = (text: string) => new TextEncoder().encode(text).length;
    return <section style={{marginBottom: 24}}>
        <Typography.Title level={5}>发布审批</Typography.Title>
        <Alert type="info" showIcon title={query.data?.requireApproval ? '此环境要求独立审批' : '此环境允许按需申请审批'}
            description="审批固定当前计划摘要，有效期 24 小时；申请人不能自审。配置或项目授权变更会使已有审批失效。批准不等于部署成功。"/>
        {(error || query.error) && <Alert style={{marginBlock: 12}} type="error" title={error || query.error?.message}/>}
        {query.data?.canRequest && <Space.Compact style={{width: '100%', marginBlock: 12}}>
            <Input value={reason} disabled={busy} maxLength={2000} placeholder="说明本次发布目的和核对内容" onChange={e => {setReason(e.target.value); setRequestKey(crypto.randomUUID());}}/>
            <Button disabled={busy || !!query.error || plan.configurationChanged || !reason.trim() || byteLength(reason) > 2000 || query.data.items.length >= query.data.maxCount} loading={busy}
                onClick={() => void run(async () => {await projectReleaseApi.requestPlanReview(projectId, plan.id, {idempotencyKey: requestKey, snapshotSha256: plan.snapshotSha256, reason}); setReason(''); setRequestKey(crypto.randomUUID());})}>申请审批</Button>
        </Space.Compact>}
        <Table<PlanReview> rowKey="id" size="small" loading={query.isPending} dataSource={query.data?.items} pagination={{pageSize: 5, showSizeChanger: false}} scroll={{x: 650}} columns={[
            {title: '申请说明', dataIndex: 'reason', ellipsis: true},
            {title: '状态', render: (_, r) => <Space wrap><Tag>{labels[r.state]}</Tag>{r.expired && <Tag color="orange">已过期</Tag>}{r.contextChanged && <Tag color="orange">上下文已变更</Tag>}</Space>},
            {title: '有效期至', dataIndex: 'expiresAt', render: value => new Date(value).toLocaleString()},
            {title: '决定说明', dataIndex: 'decisionNote', ellipsis: true},
            {title: '操作', render: (_, r) => <Space>{r.canDecide && <><Button disabled={busy || !!query.error || plan.snapshotRedacted} onClick={() => open(r, 'approved')}>批准</Button><Button danger disabled={busy || !!query.error || plan.snapshotRedacted} onClick={() => open(r, 'rejected')}>拒绝</Button></>}{r.canCancel && <Button disabled={busy || !!query.error} onClick={() => open(r, 'cancelled')}>撤销</Button>}</Space>},
        ]}/>
        <Modal title={decision ? labels[decision.action] : '审批'} open={!!decision} confirmLoading={busy} closable={!busy} mask={{closable: !busy}}
            onCancel={() => {if (!busy) setDecision(undefined);}} cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: !!query.error || byteLength(note) > 2000 || decision?.action === 'rejected' && !note.trim()}}
            onOk={() => {if (decision) void run(() => projectReleaseApi.decidePlanReview(projectId, decision.review, decision.action, note));}}>
            <Typography.Paragraph>计划摘要：<Typography.Text code>{decision?.review.snapshotSha256}</Typography.Text></Typography.Paragraph>
            <Input.TextArea rows={4} maxLength={2000} value={note} disabled={busy} placeholder={decision?.action === 'rejected' ? '填写拒绝原因' : '填写核对说明（可选）'} onChange={e => setNote(e.target.value)}/>
            {error && <Alert type="error" title={error}/>}
        </Modal>
    </section>;
}
