import {useRef, useState} from 'react';
import {Alert, Button, Descriptions, Form, Input, Select, Space, Table, Typography} from 'antd';
import {useQuery} from '@tanstack/react-query';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';
import observerScript from '../../../scripts/desktop-session/nt-desktop-session.ps1?url';
import observerSource from '../../../scripts/desktop-session/DesktopProcess.cs?url';

type Enrollment = {sid: string; sessionId: number; executableSha256: string; publicKey: string; keySha256: string};
type Observation = Pick<Enrollment, 'sid' | 'sessionId' | 'executableSha256' | 'keySha256'> & {
    challengeId: string; assetId: string; issuedAt: string; expiresAt: string;
    state: 'pending' | 'expired' | 'running' | 'not_running'; observedAt?: string;
};
type Challenge = Pick<Observation, 'challengeId' | 'assetId' | 'expiresAt' | 'sid' | 'sessionId' | 'executableSha256' | 'keySha256'> & {
    format: string; projectId: string; planId: string; snapshotSha256: string;
};
const states: Record<Observation['state'], string> = {
    pending: '等待用户采样', expired: '授权已过期', running: '采样时正在运行', not_running: '采样时未运行',
};
const digest = /^[0-9a-f]{64}$/;
const localTime = (time: string) => new Date(time).toLocaleString();

async function readJson(file: File): Promise<Record<string, unknown>> {
    if (file.size > 16384) throw new Error('请选择 16 KiB 以内的 JSON 文件。');
    const value = JSON.parse((await file.text()).replace(/^\uFEFF/, ''));
    if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('文件内容不是有效的登记或采样记录。');
    return value;
}
function enrollmentFrom(value: Record<string, unknown>): Enrollment {
    const {sid, sessionId, executableSha256, publicKey, keySha256} = value;
    if (typeof sid !== 'string' || !/^S-1-[0-9-]+$/.test(sid) || typeof sessionId !== 'number' || !Number.isSafeInteger(sessionId) || sessionId < 1 ||
        typeof executableSha256 !== 'string' || !digest.test(executableSha256) || typeof publicKey !== 'string' || !publicKey ||
        typeof keySha256 !== 'string' || !digest.test(keySha256)) throw new Error('请选择在目标桌面使用 enroll 导出的公钥登记文件。');
    return {sid, sessionId, executableSha256, publicKey, keySha256};
}
function downloadJson(name: string, value: unknown) {
    const url = URL.createObjectURL(new Blob([JSON.stringify(value, null, 2)+'\n'], {type: 'application/json'}));
    const link = document.createElement('a');
    link.href = url;
    link.download = name;
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export default function DesktopSessionPanel({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account} = useBackendRuntime();
    const base = '/projects/'+projectId+'/plans/'+plan.id+'/desktop-session';
    const list = useQuery({queryKey: ['desktop-sessions', account.id, projectId, plan.id],
        queryFn: () => requests.get<{canAuthorize: boolean; items: Observation[]}>(base, {errorMode:'local'}),
        retry: false, refetchInterval: 15000});
    const [open, setOpen] = useState(false);
    const reviews = useQuery({queryKey: ['project-release-reviews', account.id, projectId, plan.id],
        queryFn: () => projectReleaseApi.planReviews(projectId, plan.id), enabled: open, retry: false});
    const targets = plan.targets.flatMap(t => t.asset ? [{value:t.asset.id, label:t.asset.name}] : []);
    const [selected, setSelected] = useState<string>();
    const target = targets.find(t => t.value === selected) ?? targets[0];
    const [enrollment, setEnrollment] = useState<Enrollment>();
    const [fingerprint, setFingerprint] = useState('');
    const [challenge, setChallenge] = useState<Challenge>();
    const [error, setError] = useState('');
    const [message, setMessage] = useState('');
    const [busy, setBusy] = useState(false);
    const saving = useRef(false);
    const reportInput = useRef<HTMLInputElement>(null);
    const approval = reviews.data?.items.find(r => r.state==='approved' && !r.expired && !r.contextChanged &&
        r.requesterId===account.id && r.snapshotSha256===plan.snapshotSha256);
    const canIssue = !!list.data?.canAuthorize && !list.error && !plan.configurationChanged && !!reviews.data && !reviews.error &&
        (!reviews.data.requireApproval || !!approval) && !!enrollment && !!target && fingerprint.trim().toLowerCase()===enrollment.keySha256;

    async function perform(action: () => Promise<void>) {
        if (saving.current) return;
        saving.current=true; setBusy(true); setError(''); setMessage('');
        try { await action(); }
        catch(e) { setError(e instanceof Error ? e.message : '操作失败，请重试。'); }
        finally { saving.current=false; setBusy(false); }
    }
    function begin() {
        setSelected(undefined); setEnrollment(undefined); setFingerprint(''); setChallenge(undefined); setError(''); setMessage(''); setOpen(true);
    }
    function issue() {
        if (!canIssue || !target || !enrollment) return;
        void perform(async () => {
            const result = await requests.post<Challenge>(base+'/challenges', {
                ...enrollment, assetId:target.value, reviewId:reviews.data?.requireApproval ? approval?.id : undefined,
            }, {errorMode:'local'});
            if (result.format!=='nt-desktop-challenge-v1' || result.projectId!==projectId || result.planId!==plan.id ||
                result.assetId!==target.value || result.snapshotSha256!==plan.snapshotSha256 || result.sid!==enrollment.sid ||
                result.sessionId!==enrollment.sessionId || result.keySha256!==enrollment.keySha256 ||
                result.executableSha256!==enrollment.executableSha256) throw new Error('返回的授权与所选计划或桌面登记不匹配。');
            setChallenge(result);
            downloadJson('desktop-challenge.json', result);
            await list.refetch();
        });
    }
    function upload(file?: File) {
        if (!file) return;
        void perform(async () => {
            const report = await readJson(file);
            if (typeof report.payload!=='string' || typeof report.signature!=='string') throw new Error('请选择目标用户使用 observe 生成的签名采样文件。');
            await requests.post(base+'/observations', {payload: report.payload, signature: report.signature}, {errorMode:'local'});
            setMessage('签名已验证，采样结果已登记。');
            await list.refetch();
        });
    }
    return <Space orientation="vertical" style={{width:'100%', marginBlock:12}}>
        <Typography.Text strong>桌面会话运行记录</Typography.Text>
        <Typography.Text type="secondary">指定 Windows 用户签名确认采样时的程序状态。你可以在这里查看采样结果和仍待使用的授权。</Typography.Text>
        <Space wrap>
            {list.data?.canAuthorize && !list.error && !plan.configurationChanged && <Button disabled={!target || busy} onClick={begin}>授权一次采样</Button>}
            {list.data?.canAuthorize && !list.error && <Button disabled={busy} onClick={()=>reportInput.current?.click()}>导入签名采样</Button>}
            <Button size="small" loading={list.isFetching} onClick={()=>void list.refetch()}>刷新</Button>
        </Space>
        <input hidden aria-label="签名采样文件" ref={reportInput} type="file" accept=".json,application/json" onChange={e=>{
            const file=e.target.files?.[0]; e.target.value=''; upload(file);
        }}/>
        {(list.error || (error && !open)) && <Alert showIcon type="error" title={list.error?.message || error}/>}
        {message && <Alert showIcon type="success" title={message}/>}
        {list.data && !list.error && <Table<Observation> size="small" rowKey="challengeId" pagination={{pageSize:5}} scroll={{x:550}}
            dataSource={list.data.items} locale={{emptyText:'尚无桌面采样授权'}} columns={[
                {title:'目标与会话', render:(_,r)=><>{targets.find(t=>t.value===r.assetId)?.label ?? '当前目标不可见'} · 会话 {r.sessionId}<div>{r.sid}</div></>},
                {title:'结果', render:(_,r)=>states[r.state]},
                {title:'采样 / 到期时间', render:(_,r)=>localTime(r.observedAt || r.expiresAt)},
            ]}/>}
        <Modal title="授权一次桌面采样" open={open} onCancel={()=>{if(!saving.current)setOpen(false);}} closable={!busy}
            mask={{closable:!busy}} destroyOnHidden footer={challenge
                ? <Space><Button onClick={()=>downloadJson('desktop-challenge.json',challenge)}>再次下载授权</Button><Button type="primary" onClick={()=>setOpen(false)}>完成</Button></Space>
                : <Space><Button disabled={busy} onClick={()=>setOpen(false)}>取消</Button><Button type="primary" disabled={!canIssue} loading={busy} onClick={issue}>生成并下载授权</Button></Space>}>
            {error && <Alert type="error" showIcon title={error}/>}
            {challenge ? <Space orientation="vertical">
                <Alert type="success" showIcon title="授权已生成" description={'有效至 '+localTime(challenge.expiresAt)}/>
                <Typography.Text>将授权文件交给同一桌面用户，执行采样后返回本页导入签名记录。</Typography.Text>
                <Typography.Text code copyable>./nt-desktop-session.ps1 -Action observe -Policy ./desktop-policy.json -Challenge ./desktop-challenge.json -OutputFile ./desktop-report.json</Typography.Text>
            </Space> : <Form layout="vertical" disabled={busy}>
                <Form.Item label="计划中的目标资产"><Select aria-label="计划中的目标资产" value={target?.value} options={targets} onChange={id=>{setSelected(id);setEnrollment(undefined);setFingerprint('');}}/></Form.Item>
                <details style={{marginBottom:16}}><summary>首次使用：准备目标桌面</summary>
                    <Typography.Paragraph>将两个工具文件和策略模板保存到目标机的同一目录。在模板中填写经核准的程序绝对路径和 SHA-256，然后由目标用户在自己的交互桌面打开 PowerShell 7.2 或更高版本，运行登记命令。</Typography.Paragraph>
                    <Typography.Paragraph>如果 Windows 要求脚本签名，请使用组织已批准分发的工具版本。</Typography.Paragraph>
                    <Space wrap>
                        <a href={observerScript} download="nt-desktop-session.ps1">下载 PowerShell 工具</a>
                        <a href={observerSource} download="DesktopProcess.cs">下载进程检查组件</a>
                        <Button size="small" disabled={!target} onClick={()=>target && downloadJson('desktop-policy.json',{
                            projectId,planId:plan.id,assetId:target.value,snapshotSha256:plan.snapshotSha256,executablePath:'',executableSha256:'',
                        })}>下载此目标的策略模板</Button>
                    </Space>
                    <Typography.Paragraph code copyable>./nt-desktop-session.ps1 -Action enroll -Policy ./desktop-policy.json -OutputFile ./desktop-enrollment.json</Typography.Paragraph>
                </details>
                <Form.Item label="目标用户的公钥登记文件"><input aria-label="目标用户的公钥登记文件" key={target?.value} type="file" accept=".json,application/json" disabled={busy} onChange={e=>{
                    const file=e.target.files?.[0];e.target.value='';setEnrollment(undefined);setFingerprint('');
                    if(file)void perform(async()=>setEnrollment(enrollmentFrom(await readJson(file))));
                }}/></Form.Item>
                {enrollment && <><Descriptions size="small" column={1} items={[
                    {key:'sid',label:'Windows 用户 SID',children:enrollment.sid},
                    {key:'session',label:'交互会话',children:enrollment.sessionId},
                    {key:'exe',label:'程序 SHA-256',children:<Typography.Text style={{overflowWrap:'anywhere'}}>{enrollment.executableSha256}</Typography.Text>},
                ]}/><Form.Item label="核对桌面公钥指纹" validateStatus={fingerprint.trim().length>=64 && fingerprint.trim().toLowerCase()!==enrollment.keySha256 ? 'error' : undefined}
                    help={fingerprint.trim().length>=64 && fingerprint.trim().toLowerCase()!==enrollment.keySha256 ? '指纹与登记文件不符，请和目标用户再次核对。' : undefined}
                    extra="粘贴目标用户终端单独显示的 64 位 SHA-256。">
                    <Input aria-label="核对桌面公钥指纹" autoComplete="off" value={fingerprint} onChange={e=>setFingerprint(e.target.value)}/>
                </Form.Item></>}
                {reviews.error && <Alert type="error" title={reviews.error.message}/>}
                {reviews.data?.requireApproval && !approval && <Alert showIcon type="warning" title="请先取得此固定计划的有效生产审批。"/>}
            </Form>}
        </Modal>
    </Space>;
}
