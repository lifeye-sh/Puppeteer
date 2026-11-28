import {useState} from 'react';
import {useQuery, useQueryClient} from '@tanstack/react-query';
import {Alert, Button, Checkbox, Drawer, Form, Input, Space, Spin, Table, Tag, Typography} from 'antd';
import Modal from './BackendFormModal';
import requests from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Asset = {id: string; name: string; host: string; protocol: string; version: number};
type Binding = {version: number; bound: boolean; revoked: boolean; status: string; asset?: Asset; checkedAt: string};
type Proof = {password: string; totp?: string; confirmSameHost?: boolean};
const labels: Record<string, string> = {unbound: '未绑定', revoked: '设备已撤销', stale: '资产已变更，需重新确认', asset_unavailable: '绑定资产当前不可访问', unsupported: '平台暂不支持', awaiting_agent: '等待 Agent 配置并重连', ready: '只读探测通道就绪'};

export default function BackendAgentProbeBinding({agent, onClose}: {agent: {id: string; name: string; os: string}; onClose: () => void}) {
    const {account} = useBackendRuntime();
    const client = useQueryClient();
    const [page, setPage] = useState(1), [search, setSearch] = useState('');
    const [busy, setBusy] = useState(false), [error, setError] = useState(''), [saved, setSaved] = useState(false);
    const [pending, setPending] = useState<{asset?: Asset; version: number}>();
    const [form] = Form.useForm<Proof>();
    const path = `/admin/agent-gateways/${agent.id}/probe-binding`;
    const key = ['agent-probe-binding', account.id, agent.id];
    const state = useQuery({queryKey: key, queryFn: () => requests.get<Binding>(path, {errorMode: 'local'}), retry: false, refetchInterval: 5000});
    const candidates = useQuery({queryKey: ['agent-probe-assets', account.id, agent.id, page, search],
        queryFn: () => requests.get<{items: Asset[]; total: number}>(`${path}/assets?current=${page}&pageSize=10&search=${encodeURIComponent(search)}`, {errorMode: 'local'}),
        enabled: !!state.data && !state.error && !state.data.revoked, retry: false});
    const data = state.data;
    const locked = busy || !!state.error || !data;
    const refresh = () => Promise.all([client.invalidateQueries({queryKey: key}), client.invalidateQueries({queryKey: ['agent-probe-assets', account.id, agent.id]}), client.invalidateQueries({queryKey: ['agent-devices']})]);
    const choose = (asset?: Asset) => {if (!data) return; form.resetFields(); setError(''); setSaved(false); setPending({asset, version: data.version});};
    const save = async (proof: Proof) => {
        if (!pending || locked) return;
        setBusy(true); setError(''); setSaved(false);
        try {
            await requests.put(path, {assetId: pending.asset?.id ?? '', assetVersion: pending.asset?.version ?? 0,
                version: pending.version, confirmSameHost: !!pending.asset && !!proof.confirmSameHost, password: proof.password, totp: proof.totp ?? ''}, {errorMode: 'local'});
            setSaved(true);
        } catch (cause) {setError((cause as Error).message);}
        finally {form.resetFields(); setPending(undefined); await refresh(); setBusy(false);}
    };
    return <Drawer title={`${agent.name} · 本机探测绑定`} open size={880} onClose={() => {if (!busy) onClose();}} closable={!busy} mask={{closable: !busy}}>
        <Space orientation="vertical" size={16} style={{width: '100%'}}>
            <Alert type="info" showIcon title="将 Agent 与它实际运行的主机资产关联" description="仅经过该网关转发的其他资产不能绑定为本机。此处配置只读环境探测通道，可从项目计划详情发起主机探测；发布执行尚未开放。"/>
            {agent.os === 'windows' && <Alert type="warning" showIcon title="Windows Agent 安装入口尚未开放" description="可登记绑定关系；当前 Windows 采集库验证不代表 Windows Agent 服务已经可用。"/>}
            <Button loading={state.isFetching} disabled={busy} onClick={() => void refresh()}>刷新绑定状态</Button>
            {error && <Alert type="error" showIcon title={error} description="请刷新确认当前状态后再操作；不会自动重试保存。"/>}
            {saved && <Alert type="success" showIcon title="绑定设置已保存" description="旧连接已断开。请按下方说明调整 Agent 本地配置并重新连接，已有终端连接不会自动恢复。"/>}
            {state.isPending ? <Spin/> : state.error || !data ? <Alert type="error" title={state.error?.message ?? '无法读取绑定'}/> : <>
                <div><Tag color={data.status === 'ready' ? 'green' : 'orange'}>{labels[data.status] ?? '状态待确认'}</Tag><Typography.Text type="secondary">检查于 {new Date(data.checkedAt).toLocaleTimeString()}</Typography.Text></div>
                <Typography.Paragraph>当前绑定：{data.asset ? `${data.asset.name} · ${data.asset.host} (${data.asset.protocol})` : data.bound ? '资产不可访问，详细信息已隐藏' : '无'}</Typography.Paragraph>
                {data.bound && <Button danger disabled={locked} onClick={() => choose()}>解除绑定</Button>}
                {data.asset && !data.revoked && <>
                    <Typography.Paragraph>确认资产就是 Agent 本机后，在该主机现有私有 agent.json 中合并以下字段，保留其他配置，然后重启 Agent。不要将包含设备凭据的完整文件粘贴到此页面。</Typography.Paragraph>
                    <Typography.Paragraph code copyable>{JSON.stringify({probeAssetId: data.asset.id})}</Typography.Paragraph>
                    <Typography.Text type="secondary">通道就绪仅表示可以进行基础只读采集，不代表已满足部署要求。</Typography.Text>
                </>}
                {!data.bound && <Typography.Paragraph>如已解除绑定，请从 Agent 私有配置中移除 probeAssetId 字段后重启，否则启用了旧绑定的 Agent 会被拒绝连接。</Typography.Paragraph>}
                {!data.revoked && <>
                    <Typography.Title level={5}>选择 Agent 所在主机的资产</Typography.Title>
                    <Input.Search aria-label="搜索本机绑定资产" placeholder="按资产名称或地址搜索" allowClear onSearch={value => {setSearch(value); setPage(1);}}/>
                    <Typography.Text type="secondary">仅显示当前授权且符合访问策略的启用资产。资产变更后必须重新确认；翻页按资产清单计数，策略过滤可能使页面为空。</Typography.Text>
                    {candidates.error ? <Alert type="error" title={candidates.error.message}/> : <Table<Asset> rowKey="id" loading={candidates.isFetching} dataSource={candidates.data?.items ?? []} scroll={{x: 650}}
                        pagination={{current: page, pageSize: 10, total: candidates.data?.total ?? 0, showSizeChanger: false, onChange: setPage}}
                        columns={[{title: '资产', dataIndex: 'name'}, {title: '地址', dataIndex: 'host'}, {title: '协议', dataIndex: 'protocol'},
                            {title: '操作', render: (_, asset) => <Button disabled={locked || !!candidates.error} onClick={() => choose(asset)}>{data.asset?.id === asset.id ? '重新确认绑定' : '绑定此主机'}</Button>}]}/>}</>}
            </>}
        </Space>
        <Modal title={pending?.asset ? '确认本机资产绑定' : '解除本机资产绑定'} open={!!pending} confirmLoading={busy} closable={!busy} mask={{closable: !busy}} forceRender
            onCancel={() => {if (!busy) {form.resetFields(); setPending(undefined);}}} onOk={() => form.submit()}
            okButtonProps={{disabled: locked || data?.version !== pending?.version}}>
            <Alert type="warning" showIcon title="保存将断开此 Agent 的现有连接" description="经此网关转发的终端和文件传输也可能中断；它们不会自动恢复。不会运行部署脚本或修改远端服务。" style={{marginBottom: 16}}/>
            {data?.version !== pending?.version && <Alert type="warning" title="绑定已被其他操作修改，请关闭后重新选择。"/>}
            <Form form={form} layout="vertical" onFinish={v => void save(v)}>
                {pending?.asset && <><Typography.Paragraph>{pending.asset.name} · {pending.asset.host}</Typography.Paragraph>
                    <Form.Item name="confirmSameHost" valuePropName="checked" rules={[{validator: (_, value) => value ? Promise.resolve() : Promise.reject(new Error('请确认资产与 Agent 位于同一主机'))}]}><Checkbox>我已核实该资产就是 Agent 实际运行的主机</Checkbox></Form.Item></>}
                <Form.Item name="password" label="当前账号密码" rules={[{required: true}]}><Input.Password autoComplete="current-password" maxLength={1024}/></Form.Item>
                <Form.Item name="totp" label="新的 MFA 动态口令（已绑定时必填）"><Input autoComplete="one-time-code" inputMode="numeric" maxLength={6}/></Form.Item>
            </Form>
        </Modal>
    </Drawer>;
}
