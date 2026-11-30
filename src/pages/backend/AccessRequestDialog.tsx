import {useEffect, useRef, useState} from 'react';
import {Alert, Button, DatePicker, Form, Input, InputNumber, Select, Space} from 'antd';
import type {Dayjs} from 'dayjs';
import {Link} from 'react-router-dom';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import requests from '@/api/core/requests';
import {isApiError} from '@/api/core/api-error';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from './BackendFormModal';
import {lookupAccessSubmission, useAccessSubmission} from './access-submission';
import {prepareAccessRequest, type RequestableAsset} from './access-request-draft';

type Fields = {target: string; reason: string; durationMinutes: number; requestedStart?: Dayjs};
type Props = {prompt?: string; onCancel: () => void; onSubmitted: (id: string) => void};
const options = {errorMode: 'local' as const};

export default function AccessRequestDialog({prompt, onCancel, onSubmitted}: Props) {
    const {account} = useBackendRuntime();
    const cache = useQueryClient();
    const assets = useQuery({queryKey: ['r08-requestable', account.id],
        queryFn: () => requests.get<RequestableAsset[]>('/portal/requestable-assets', options)});
    const [form] = Form.useForm<Fields>();
    const target = Form.useWatch('target', form);
    const candidates = assets.data ?? [];
    const selected = candidates.find(a => a.id + ':' + a.scopeId === target);
    const submitting = useRef(false);
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const {reference, save} = useAccessSubmission();
    const [recoveryKey, setRecoveryKey] = useState(() => reference && !reference.id ? reference.key : '');
    const recovered = useRef(false);
    const lookup = useQuery({
        queryKey: ['access-submission-lookup', account.id, recoveryKey], enabled: !!recoveryKey,
        queryFn: () => lookupAccessSubmission(recoveryKey), retry: false, refetchOnWindowFocus: false,
    });
    const olderServer = isApiError(lookup.error) && [404, 405].includes(lookup.error.status);
    const canSubmit = !recoveryKey || (!lookup.isFetching && lookup.isSuccess && lookup.data.id === '');
    useEffect(() => {
        if (!recoveryKey || !lookup.data?.id || recovered.current) return;
        recovered.current = true;
        save({key: recoveryKey, ...lookup.data});
        void cache.invalidateQueries({queryKey: ['r08-requests']});
        onSubmitted(lookup.data.id);
    }, [recoveryKey, lookup.data, save, cache, onSubmitted]);
    async function submit() {
        if (submitting.current || !canSubmit || !selected) return;
        submitting.current = true;
        setBusy(true);
        try {
            const values = await form.validateFields();
            if (values.target !== selected.id + ':' + selected.scopeId) return;
            setError('');
            const key = recoveryKey || crypto.randomUUID();
            save({key});
            try {
                const result = await requests.post<{id: string; status?: string}>('/access-requests', {
                    resourceId: selected.id, scopeId: selected.scopeId, reason: values.reason.trim(),
                    durationMinutes: values.durationMinutes, requestedStart: values.requestedStart?.toISOString(),
                }, {...options, idempotencyKey: key});
                if (!result?.id) throw new Error('未取得申请编号');
                void cache.invalidateQueries({queryKey: ['r08-requests']});
                save({key, id: result.id, status: result.status});
                onSubmitted(result.id);
            } catch (cause) {
                if (!isApiError(cause) || cause.status === 0 || cause.status >= 500 || cause.status === 408) {
                    setRecoveryKey(key);
                    if (key === recoveryKey) void lookup.refetch();
                } else {
                    if (!recoveryKey) save(reference);
                    else void lookup.refetch();
                    setError(cause.message);
                }
            }
        } finally {
            submitting.current = false;
            setBusy(false);
        }
    }
    return <Modal open title={prompt === undefined ? '申请临时访问' : '小P · 核对访问申请'}
        okText="提交申请" cancelText="取消" confirmLoading={busy}
        okButtonProps={{disabled: !selected || assets.isError || !canSubmit}}
        onCancel={() => {if (!submitting.current) onCancel()}} onOk={submit}>
        <Space orientation="vertical" style={{width: '100%'}}>
            {prompt && <Alert type="info" title="请核对从原话识别的字段和开始时间" description={prompt}/>}
            {assets.isError && <Alert type="error" title="可申请资源加载失败" description={assets.error.message}
                action={<Button onClick={() => void assets.refetch()}>重试</Button>}/>}
            {assets.isLoading && <span role="status">正在读取你可申请的资源…</span>}
            {assets.isSuccess && !candidates.length && <Alert type="info" title="当前账号没有可申请的资源，请联系管理员核对审批范围。"/>}
            {error && <Alert type="error" title={error}/>}
            {recoveryKey && <Alert type={lookup.isError ? 'warning' : 'info'} showIcon
                title={lookup.isFetching ? '正在核对上次提交的回执…' : lookup.isError ? '暂时无法核对上次提交的回执' :
                    lookup.data?.id ? '已找回上次的申请' : '暂未查到上次的申请。请核对表单，再决定是否以原编号提交。'}
                description={<Space wrap><Button size="small" disabled={lookup.isFetching || busy} onClick={() => void lookup.refetch()}>重新核对</Button>
                    <Link to="/x-access-request" onClick={onCancel}>查看我的申请</Link>
                    {olderServer && <Button size="small" onClick={() => {save(null); onCancel()}}>我已核对记录，结束核对</Button>}
                </Space>}/>}
            {assets.isSuccess && candidates.length > 0 && <Form form={form} layout="vertical" disabled={busy || !canSubmit}
                initialValues={prompt === undefined ? {durationMinutes: 30} : prepareAccessRequest(prompt, candidates)}>
                <Form.Item name="target" label="资源与审批范围" rules={[{required: true}]}>
                    <Select showSearch optionFilterProp="label" placeholder="请选择资源和审批范围" options={candidates.map(v =>
                        ({value: v.id + ':' + v.scopeId, label: v.name + ' · ' + v.scopeName + '（最长 ' + v.maxMinutes + ' 分钟）'}))}/>
                </Form.Item>
                <Form.Item name="durationMinutes" label="申请时长（分钟）" rules={[{required: true},
                    {type: 'integer', min: 1, max: selected?.maxMinutes ?? 10080, message: '请输入审批范围内的整数分钟数'}]}>
                    <InputNumber min={1} max={selected?.maxMinutes ?? 10080}/>
                </Form.Item>
                <Form.Item name="requestedStart" label="开始时间（留空为批准后立即生效）"><DatePicker showTime/></Form.Item>
                <Form.Item name="reason" label="申请事由" rules={[{required: true, whitespace: true}]}>
                    <Input.TextArea maxLength={2000} rows={3}/>
                </Form.Item>
            </Form>}
        </Space>
    </Modal>;
}
