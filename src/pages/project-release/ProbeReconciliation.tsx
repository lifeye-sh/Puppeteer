import {useState} from 'react';
import {Alert, Button, Checkbox, Form, Input, Typography} from 'antd';
import Modal from '@/pages/backend/BackendFormModal';
import {projectReleaseApi, type ProbeRun} from '@/api/project-release-api';

type Proof = {note: string; confirmReadOnly: boolean; password: string; totp?: string};

export default function ProbeReconciliation({projectId, run, disabled, onChange}: {projectId: string; run: ProbeRun; disabled: boolean; onChange: () => Promise<unknown>}) {
    const [pending, setPending] = useState<{id: string; sha: string; asset: string}>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [form] = Form.useForm<Proof>();
    const stale = disabled || !run.canReconcile || run.id !== pending?.id || run.snapshotSha256 !== pending?.sha;
    const save = async (values: Proof) => {
        if (!pending || busy || stale) return;
        setBusy(true); setError('');
        try {await projectReleaseApi.reconcileProbeRun(projectId, pending.id, {...values, snapshotSha256: pending.sha, totp: values.totp ?? ''});}
        catch (cause) {setError(`${(cause as Error).message}。请刷新核对当前状态；不会自动重试。`);}
        finally {form.resetFields(); setPending(undefined); await onChange(); setBusy(false);}
    };
    return <>
        <Button disabled={disabled || busy || !run.canReconcile} onClick={() => {form.resetFields(); setError(''); setPending({id: run.id, sha: run.snapshotSha256, asset: run.asset?.name ?? ''});}}>核对并解除占用</Button>
        {error && <Alert type="error" title={error}/>}
        <Modal title="核对未知结果并解除占用" okText="确认解除占用" open={!!pending} forceRender confirmLoading={busy} closable={!busy} mask={{closable: !busy}}
            onCancel={() => {if (!busy) {form.resetFields(); setPending(undefined);}}} onOk={() => form.submit()} okButtonProps={{disabled: stale || busy}}>
            <Alert type="warning" showIcon title="原始结果仍保留为未知" description="此操作仅解除这次只读主机探测的资产占用，不确认远端已停止，也不标记探测成功。不会重发请求或开始部署；旧回执仍会被拒绝。" style={{marginBottom: 16}}/>
            <Typography.Paragraph>目标：{pending?.asset} · 运行：{pending?.id}</Typography.Paragraph>
            {!!pending && stale && <Alert type="warning" title="当前记录或权限已变化，请关闭后重新查看。"/>}
            <Form form={form} layout="vertical" disabled={busy} onFinish={v => void save(v)}>
                <Form.Item name="note" label="核对说明" extra="记录核对依据和允许解除占用的原因，请勿填写密码、令牌等敏感信息。" rules={[{required: true, whitespace: true}, {max: 1000}]}><Input.TextArea rows={4} maxLength={1000} showCount/></Form.Item>
                <Form.Item name="confirmReadOnly" valuePropName="checked" rules={[{validator: (_, v) => v ? Promise.resolve() : Promise.reject(new Error('请确认只读探测的核对结论'))}]}><Checkbox>我已核对这次只读探测，理解结果仍为未知，并确认允许解除其资产占用</Checkbox></Form.Item>
                <Form.Item name="password" label="当前账号密码" rules={[{required: true}]}><Input.Password autoComplete="current-password" maxLength={1024}/></Form.Item>
                <Form.Item name="totp" label="新的 MFA 动态口令（已绑定时必填）"><Input autoComplete="one-time-code" inputMode="numeric" maxLength={6}/></Form.Item>
            </Form>
        </Modal>
    </>;
}
