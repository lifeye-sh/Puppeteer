import {useState} from 'react';
import {Alert, Button, Descriptions, Form, Input, Select, Typography, type FormInstance} from 'antd';
import {projectReleaseApi, type PlatformTaskSchedule, type RuntimeConfig, type TaskSchedule} from '@/api/project-release-api';

type PlatformFields = Pick<PlatformTaskSchedule, 'cron' | 'timezone' | 'misfire'>;
export interface RuntimeFormValues extends RuntimeConfig {
    scheduleOwner: 'manual' | TaskSchedule['owner'];
    platformSchedule: PlatformFields;
}

const ownerLabels = {manual: '手动', platform: '平台调度', system: '操作系统调度'};
const misfireLabels = {skip: '跳过错过的运行', fire_once: '合并补执行一次'};
const overlapLabel = '跳过与上次运行重叠的触发';

export function scheduleFromForm(values: RuntimeFormValues): TaskSchedule | undefined {
    if (values.scheduleOwner === 'platform') return platformSchedule(values.platformSchedule);
    if (values.scheduleOwner === 'system') return {owner: 'system'};
    return undefined;
}

function platformSchedule({cron, timezone, misfire}: PlatformFields): PlatformTaskSchedule {
    return {owner: 'platform', cron: cron.trim(), timezone: timezone.trim(), misfire, overlap: 'skip'};
}

function PreviewTimes({times, zone}: {times: string[]; zone: string}) {
    let formatter: Intl.DateTimeFormat;
    try {
        formatter = new Intl.DateTimeFormat('zh-CN', {timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZoneName: 'short'});
    } catch {
        return <><Typography.Text>预计时间（UTC）</Typography.Text><ol>{times.map(t => <li key={t}><time dateTime={t}>{t}</time></li>)}</ol></>;
    }
    return <><Typography.Text>预计时间（{zone}）</Typography.Text><ol>{times.map(t =>
        <li key={t}><time dateTime={t}>{formatter.format(new Date(t))}</time></li>)}</ol></>;
}

export function TaskScheduleSummary({schedule, next}: {schedule?: TaskSchedule; next?: string[]}) {
    return <>
        <Descriptions bordered column={1} size="small" items={[
            {key: 'owner', label: '调度归属', children: ownerLabels[schedule?.owner ?? 'manual']},
            ...(schedule?.owner === 'platform' ? [
                {key: 'cron', label: 'Cron 表达式', children: <Typography.Text code>{schedule.cron}</Typography.Text>},
                {key: 'zone', label: '时区', children: schedule.timezone},
                {key: 'missed', label: '漏跑策略', children: misfireLabels[schedule.misfire]},
                {key: 'overlap', label: '并发策略', children: overlapLabel},
            ] : []),
        ]}/>
        {schedule?.owner === 'platform' && !!next?.length && <PreviewTimes times={next} zone={schedule.timezone}/>}
    </>;
}

function PreviewButton({project, unit, form}: {project: string; unit: string; form: FormInstance<RuntimeFormValues>}) {
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [preview, setPreview] = useState<{times: string[]; zone: string}>();
    async function previewTimes() {
        setPreview(undefined);
        setError('');
        setBusy(true);
        try {
            await form.validateFields([['platformSchedule', 'cron'], ['platformSchedule', 'timezone'], ['platformSchedule', 'misfire']]);
            const schedule = platformSchedule(form.getFieldValue('platformSchedule'));
            const times = await projectReleaseApi.previewTaskSchedule(project, unit, schedule);
            setPreview({times, zone: schedule.timezone});
        } catch (cause) {
            if (cause instanceof Error) setError(cause.message);
        } finally {
            setBusy(false);
        }
    }
    return <>
        <Button loading={busy} onClick={() => void previewTimes()}>预览时间</Button>
        {error && <Alert type="error" showIcon title={error}/>}
        {preview && <PreviewTimes times={preview.times} zone={preview.zone}/>}
    </>;
}

export default function TaskScheduleFields({project, unit, form}: {project: string; unit: string; form: FormInstance<RuntimeFormValues>}) {
    const owner = Form.useWatch('scheduleOwner', form);
    const platform = Form.useWatch('platformSchedule', form);
    return <>
        <Form.Item name="scheduleOwner" label="调度归属" rules={[{required: true}]} extra="每个任务选择一个调度来源。保存并创建计划后，在计划详情登记目标机，再按所选方式运行。">
            <Select options={Object.entries(ownerLabels).map(([value, label]) => ({value, label}))}/>
        </Form.Item>
        {owner === 'platform' && <>
            <Form.Item name={['platformSchedule', 'cron']} label="Cron 表达式" rules={[{required: true, message: '请输入五段 Cron 表达式'}, {pattern: /^\s*\S+(?:\s+\S+){4}\s*$/, message: '依次填写分、时、日、月、星期'}]}>
                <Input placeholder="0 9 * * 1-5" maxLength={200}/>
            </Form.Item>
            <Form.Item name={['platformSchedule', 'timezone']} label="IANA 时区" rules={[{required: true, whitespace: true, message: '请输入 IANA 时区'}]}>
                <Input placeholder="Asia/Shanghai"/>
            </Form.Item>
            <Form.Item name={['platformSchedule', 'misfire']} label="漏跑策略" rules={[{required: true}]}>
                <Select options={Object.entries(misfireLabels).map(([value, label]) => ({value, label}))}/>
            </Form.Item>
            <Typography.Paragraph>并发策略为{overlapLabel}。</Typography.Paragraph>
            <PreviewButton key={JSON.stringify([project, unit, platform])} project={project} unit={unit} form={form}/>
        </>}
    </>;
}
