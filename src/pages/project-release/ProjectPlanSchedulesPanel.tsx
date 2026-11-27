import ProjectWorkspacePanel from './ProjectWorkspacePanel';
import {useRef, useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Form, Input, Space, Spin, Table, Tag, Typography} from 'antd';
import dayjs from 'dayjs';
import Modal from '@/pages/backend/BackendFormModal';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {projectReleaseApi, type PlanSchedule, type PlanScheduleInput, type PlanScheduleState, type ProjectConfiguration} from '@/api/project-release-api';
import PromotionSourceFields from './PromotionSourceFields';

type FormValues = Omit<PlanScheduleInput, 'idempotencyKey'>;
const stateLabels: Record<PlanScheduleState, string> = {pending: '待触发', created: '已生成草案', failed: '失败', missed: '已错过', canceled: '已取消'};
const reasonLabels: Record<string, string> = {
    permission_denied: '项目或资产权限不足', configuration_changed: '固定配置已变更',
    promotion_unverified: '来源计划缺少有效的成功回执', conflict: '项目状态或计划存在冲突',
    invalid: '预约配置无效', expired: '已超过触发窗口', operator_canceled: '操作者已取消', restored: '恢复隔离使预约失效',
};
const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const localTime = (timestamp: string) => dayjs(timestamp).format('YYYY-MM-DD HH:mm:ss Z');

export default function ProjectPlanSchedulesPanel({configuration, onClose, onOpenPlan}: {
    configuration: ProjectConfiguration; onClose: () => void; onOpenPlan: (unitId: string, planId: string) => void;
}) {
    const {account, capabilities} = useBackendRuntime();
    const projectId = configuration.project.id;
    const schedules = useQuery({queryKey: ['project-release-plan-schedules', account.id, projectId], queryFn: () => projectReleaseApi.planSchedules(projectId), retry: false, refetchInterval: 15000});
    const readable = !!schedules.data && !schedules.error;
    const canManage = readable && !!schedules.data?.canManage;
    const canCreate = canManage && !configuration.project.archived;
    const plans = useQuery({queryKey: ['project-release-plans', account.id, projectId], queryFn: () => projectReleaseApi.plans(projectId), enabled: readable, retry: false});
    const items = schedules.data?.items ?? [];
    const pendingCount = items.filter(schedule => schedule.state === 'pending').length;
    const [creating, setCreating] = useState(false);
    const [canceling, setCanceling] = useState<PlanSchedule>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<FormValues>();
    const localValue = Form.useWatch('scheduledAt', form);
    const preview = localValue ? dayjs(localValue) : undefined;
    const attempt = useRef<{payload: string; key: string} | null>(null);
    const closeEditor = () => {setCreating(false); setCanceling(undefined); setError(''); form.resetFields(); attempt.current = null;};
    const refresh = () => Promise.all([schedules.refetch(), plans.refetch()]);
    const mutate = async (operation: () => Promise<PlanSchedule>) => {
        if (!canManage || busy) return;
        setBusy(true); setError('');
        try {await operation(); closeEditor();}
        catch (cause) {setError((cause as Error).message);}
        finally {await schedules.refetch(); setBusy(false);}
    };
    const submit = async () => {
        if (!canCreate || plans.error || !plans.data || busy) return;
        const fields = await form.validateFields();
        const scheduledAt = dayjs(fields.scheduledAt).toISOString();
        const input: FormValues = {name: fields.name.trim(), unitId: fields.unitId, sourcePlanId: fields.sourcePlanId, scheduledAt};
        const payload = JSON.stringify(input);
        if (attempt.current?.payload !== payload) {
            if (Date.parse(scheduledAt) <= Date.now()) {form.setFields([{name: 'scheduledAt', errors: ['请选择将来的时间']}]); return;}
            attempt.current = {payload, key: crypto.randomUUID()};
        }
        const idempotencyKey = attempt.current.key;
        await mutate(() => projectReleaseApi.createPlanSchedule(projectId, {...input, idempotencyKey}));
    };
    return <ProjectWorkspacePanel open title="定时晋级" size={960} onClose={() => {if (!busy) onClose();}} closable={!busy} maskClosable={!busy}>
        <Typography.Paragraph>到点后核验来源计划的成功回执和固定配置，生成生产晋级草案。生产部署仍需审批并执行。</Typography.Paragraph>
        <Space wrap style={{marginBottom: 16}}>
            <Button type="primary" disabled={!canCreate || busy || pendingCount >= 32} onClick={() => {closeEditor(); setCreating(true);}}>新建预约</Button>
            <Button loading={schedules.isFetching} onClick={() => void (readable ? refresh() : schedules.refetch())}>刷新预约</Button>
            <Typography.Text type="secondary">显示时区 {timezone}{readable && ` · 待触发 ${pendingCount}/32`}</Typography.Text>
        </Space>
        {schedules.isPending ? <Spin/> : !readable ? <Alert type="error" title={schedules.error?.message ?? '无法读取预约'}/> :
            <Table<PlanSchedule> rowKey="id" size="small" dataSource={items} pagination={{pageSize: 10, showSizeChanger: false}} scroll={{x: 760}} columns={[
                {title: '预约名称', dataIndex: 'name'},
                {title: '生产部署单元', render: (_, item) => (configuration.units.find(unit => unit.id === item.unitId)?.name ?? item.unitId) || '已删除'},
                {title: '来源计划', render: (_, item) => (plans.data?.items.find(plan => plan.id === item.sourcePlanId)?.name ?? item.sourcePlanId) || '已删除'},
                {title: '预约时间', render: (_, item) => <Space orientation="vertical" size={0}><time dateTime={item.scheduledAt}>{localTime(item.scheduledAt)}</time>
                    <Typography.Text type="secondary">窗口截止 {localTime(item.expiresAt)}</Typography.Text></Space>},
                {title: '状态', render: (_, item) => <Space orientation="vertical" size={0}>
                    <Tag>{stateLabels[item.state]}</Tag>{item.reason && <Typography.Text type="secondary">{reasonLabels[item.reason] ?? item.reason}</Typography.Text>}
                </Space>},
                {title: '操作', render: (_, item) => {
                    if (item.state === 'pending') return <Button size="small" disabled={!canManage || busy} onClick={() => {setError(''); setCanceling(item);}}>取消预约</Button>;
                    if (item.state === 'created' && !item.planId) return <Typography.Text type="secondary">草案已删除</Typography.Text>;
                    if (item.planId && item.unitId && capabilities.features['projects.plans']?.state === 'available') return <Button size="small" onClick={() => onOpenPlan(item.unitId, item.planId)}>查看草案</Button>;
                    return item.planId || '—';
                }},
            ]}/>}
        <Modal open={creating && canCreate} title="新建预约" confirmLoading={busy} closable={!busy} mask={{closable: !busy}}
            cancelButtonProps={{disabled: busy}} okButtonProps={{disabled: !plans.data || !!plans.error}} okText="保存预约" onCancel={closeEditor} onOk={submit}>
            {(error || plans.error) && <Alert type="error" title={error || plans.error?.message}/>}
            <Form form={form} layout="vertical" disabled={busy}>
                <Form.Item name="name" label="预约名称" rules={[{required: true, whitespace: true, message: '请输入预约名称'}]}><Input maxLength={64}/></Form.Item>
                <PromotionSourceFields configuration={configuration} plans={plans.data?.items ?? []} loading={plans.isFetching}/>
                <Form.Item name="scheduledAt" label={`预约时间（${timezone}）`} rules={[{required: true, message: '请选择预约时间'},
                    {validator: (_, value?: string) => {
                        if (!value) return Promise.resolve();
                        const format = value.length === 16 ? 'YYYY-MM-DDTHH:mm' : 'YYYY-MM-DDTHH:mm:ss';
                        return dayjs(value).format(format) === value ? Promise.resolve() : Promise.reject(new Error('该本地时间无效，请重新选择'));
                    }}]} extra={preview?.isValid() ? `对应 UTC ${preview.toISOString()}` : '时间按当前浏览器时区输入，触发窗口为预约时间起十分钟。'}>
                    <Input type="datetime-local" step="1"/>
                </Form.Item>
            </Form>
        </Modal>
        <Modal open={!!canceling && canManage} title={`取消预约「${canceling?.name ?? ''}」？`} okText="确认取消" okButtonProps={{danger: true}}
            confirmLoading={busy} closable={!busy} mask={{closable: !busy}} cancelButtonProps={{disabled: busy}} onCancel={closeEditor}
            onOk={() => canceling && mutate(() => projectReleaseApi.cancelPlanSchedule(projectId, canceling))}>
            {error && <Alert type="error" title={error}/>}
            <Typography.Paragraph>预约取消后将停止等待，到点不会生成草案。</Typography.Paragraph>
        </Modal>
    </ProjectWorkspacePanel>;
}
