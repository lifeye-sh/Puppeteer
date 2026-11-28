import {useState} from 'react';
import {Alert, Button, Descriptions, Select, Space, Typography} from 'antd';
import {projectReleaseApi, type ReleasePlanDetail, type SSHPreflight} from '@/api/project-release-api';

const directory = {present: '存在', missing: '不存在', unavailable: '无法核实'};
function SSHObservation({projectId, plan, assetId}: {projectId: string; plan: ReleasePlanDetail; assetId: string}) {
    const [value, setValue] = useState<SSHPreflight>();
    const [error, setError] = useState('');
    const [busy, setBusy] = useState(false);
    async function run() {
        setBusy(true); setValue(undefined); setError('');
        try {setValue(await projectReleaseApi.sshPreflight(projectId, plan.id, plan.snapshotSha256, assetId));}
        catch (cause) {setError((cause as Error).message);}
        finally {setBusy(false);}
    }
    const e = value?.evidence;
    return <>
        <Button loading={busy} disabled={busy} onClick={() => void run()}>检查 SSH 目标</Button>
        {error && <Alert type="error" title={error}/>}
        {value && e && <Descriptions bordered size="small" column={1} items={[
            {key: 'at', label: '检查时间', children: new Date(e.observedAt).toLocaleString()},
            {key: 'arch', label: '主机架构', children: e.architecture + (value.architectureMatches ? ' · 与计划一致' : ' · 与计划不一致')},
            {key: 'dir', label: '部署目录', children: directory[e.directory] + (e.directory === 'present' ? (e.writable ? ' · 当前 SSH 用户可写' : ' · 未证实可写') : '')},
            {key: 'disk', label: '制品所需空间', children: value.requiredBytes.toLocaleString() + ' B（压缩包及展开文件）'},
            {key: 'free', label: '可用空间', children: e.directory === 'present' ? e.freeBytes.toLocaleString() + ' B' + (value.diskSufficient ? ' · 满足制品需求' : ' · 空间不足') : '无法核实'},
            {key: 'systemd', label: 'systemd 运行目录', children: e.systemd ? '存在' : '未发现'},
            {key: 'docker', label: '/usr/bin/docker', children: e.dockerCLI ? '存在可执行文件' : '未发现可执行文件'},
        ]}/>}
    </>;
}
export default function PlanSSHPreflight({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const [selected,setSelected] = useState<string>();
    const targets = plan.targets.flatMap(t => t.asset?.protocol === 'ssh' ? [t.asset] : []);
    const asset = targets.find(t => t.id === selected) ?? targets[0];
    if (!asset || plan.configurationChanged) return null;
    return <section style={{marginBottom: 20}}>
        <Typography.Title level={5}>Linux SSH 预检</Typography.Title>
        <Typography.Paragraph>使用资产已信任的主机密钥连接，并以资产凭证的身份运行已安装的只读预检助手。</Typography.Paragraph>
        <Space orientation="vertical">
            <Select aria-label="SSH 预检目标" style={{minWidth: 230}} value={asset.id} options={targets.map(t => ({value: t.id, label: t.name}))} onChange={setSelected}/>
            <SSHObservation key={asset.id} projectId={projectId} plan={plan} assetId={asset.id}/>
        </Space>
    </section>;
}
