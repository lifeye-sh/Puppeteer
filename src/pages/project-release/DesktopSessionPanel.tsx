import {useRef, useState} from 'react';
import {Alert, Button, Descriptions, Form, Input, Select, Space, Table, Typography} from 'antd';
import {useQuery} from '@tanstack/react-query';
import requests from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';
import observerScript from '../../../scripts/desktop-session/nt-desktop-session.ps1?url';
import observerSource from '../../../scripts/desktop-session/DesktopProcess.cs?url';
import loginTools from '../../../scripts/desktop-session/DesktopLogin.psm1?url';
import desktopLauncher from '../../../scripts/desktop-session/nt-desktop-launch.ps1?url';

type Enrollment = {sid: string; sessionId: number; executableSha256: string; publicKey: string; keySha256: string};
type DesktopOperation = 'observe' | 'launch' | 'enable_login';
const operations: Record<DesktopOperation,string> = {observe:'采样运行状态',launch:'在当前会话启动',enable_login:'启用登录时启动'};
type Observation = Pick<Enrollment, 'sid' | 'sessionId' | 'executableSha256' | 'keySha256'> & {
    challengeId: string; assetId: string; issuedAt: string; expiresAt: string;
    operation?: DesktopOperation;
    state: 'pending' | 'expired' | 'running' | 'not_running' | 'claimed' | 'unconfirmed' | 'waiting_login' | 'exited' | 'failed'; observedAt?: string;
};
type Challenge = Pick<Observation, 'challengeId' | 'assetId' | 'expiresAt' | 'sid' | 'sessionId' | 'executableSha256' | 'keySha256'> & {
    format: string; projectId: string; planId: string; snapshotSha256: string; operation?: DesktopOperation;
};
const states: Record<Observation['state'], string> = {
    pending: '等待桌面用户操作', expired: '授权已过期', running: '记录时正在运行', not_running: '记录时未运行',
    claimed:'已领取，等待签名回报', unconfirmed:'已领取，执行结果待核实', waiting_login:'已启用，等待用户登录', exited:'程序正常退出', failed:'启动失败或异常退出',
};
function desktopState(row:Observation) {
    if (!row.operation || row.operation==='observe') {
        if (row.state==='pending') return '等待用户采样';
        if (row.state==='running') return '采样时正在运行';
        if (row.state==='not_running') return '采样时未运行';
    }
    return states[row.state]??row.state;
}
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
        queryFn: () => requests.get<{canAuthorize: boolean; supportsDesktopActions?:boolean; items: Observation[]}>(base, {errorMode:'local'}),
        retry: false, refetchInterval: 15000});
    const [open, setOpen] = useState(false);
    const reviews = useQuery({queryKey: ['project-release-reviews', account.id, projectId, plan.id],
        queryFn: () => projectReleaseApi.planReviews(projectId, plan.id), enabled: open, retry: false});
    const targets = plan.targets.flatMap(t => t.asset ? [{value:t.asset.id, label:t.asset.name}] : []);
    const [selected, setSelected] = useState<string>();
    const [operation,setOperation]=useState<DesktopOperation>('observe');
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
        setSelected(undefined); setOperation('observe'); setEnrollment(undefined); setFingerprint(''); setChallenge(undefined); setError(''); setMessage(''); setOpen(true);
    }
    function issue() {
        if (!canIssue || !target || !enrollment || (operation!=='observe'&&!list.data?.supportsDesktopActions)) return;
        void perform(async () => {
            const result = await requests.post<Challenge>(base+'/challenges', {
                ...enrollment, assetId:target.value, reviewId:reviews.data?.requireApproval ? approval?.id : undefined,
                ...(operation==='observe'?{}:{operation}),
            }, {errorMode:'local'});
            if (result.format!=='nt-desktop-challenge-v1' || result.projectId!==projectId || result.planId!==plan.id ||
                result.assetId!==target.value || result.snapshotSha256!==plan.snapshotSha256 || result.sid!==enrollment.sid ||
                result.sessionId!==enrollment.sessionId || result.keySha256!==enrollment.keySha256 ||
                result.executableSha256!==enrollment.executableSha256 || (result.operation??'observe')!==operation) throw new Error('返回的授权与所选操作、计划或桌面登记不匹配。');
            setChallenge(result);
            downloadJson('desktop-challenge.json', result);
            await list.refetch();
        });
    }
    function upload(file?: File) {
        if (!file) return;
        void perform(async () => {
            const report = await readJson(file);
            if (typeof report.payload!=='string' || typeof report.signature!=='string') throw new Error('请选择目标桌面工具生成的签名记录。');
            await requests.post(base+'/observations', {payload: report.payload, signature: report.signature}, {errorMode:'local'});
            setMessage('签名已验证，桌面记录已登记。');
            await list.refetch();
        });
    }
    return <Space orientation="vertical" style={{width:'100%', marginBlock:12}}>
        <Typography.Text strong>桌面会话运行记录</Typography.Text>
        <Typography.Text type="secondary">{list.data?.supportsDesktopActions?'选择指定用户和会话，授权采样、启动程序或设置登录启动。目标用户执行操作后在此导入签名记录。':'指定 Windows 用户签名确认采样时的程序状态。你可以在这里查看采样结果和仍待使用的授权。'}</Typography.Text>
        <Space wrap>
            {list.data?.canAuthorize && !list.error && !plan.configurationChanged && <Button disabled={!target || busy} onClick={begin}>{list.data.supportsDesktopActions?'授权桌面操作':'授权一次采样'}</Button>}
            {list.data?.canAuthorize && !list.error && <Button disabled={busy} onClick={()=>reportInput.current?.click()}>{list.data.supportsDesktopActions?'导入签名记录':'导入签名采样'}</Button>}
            <Button size="small" loading={list.isFetching} onClick={()=>void list.refetch()}>刷新</Button>
        </Space>
        <input hidden aria-label="签名采样文件" ref={reportInput} type="file" accept=".json,application/json" onChange={e=>{
            const file=e.target.files?.[0]; e.target.value=''; upload(file);
        }}/>
        {(list.error || (error && !open)) && <Alert showIcon type="error" title={list.error?.message || error}/>}
        {message && <Alert showIcon type="success" title={message}/>}
        {list.data && !list.error && <Table<Observation> size="small" rowKey="challengeId" pagination={{pageSize:5}} scroll={{x:550}}
            dataSource={list.data.items} locale={{emptyText:'尚无桌面会话授权'}} columns={[
                {title:'目标与会话', render:(_,r)=><>{targets.find(t=>t.value===r.assetId)?.label ?? '当前目标不可见'} · 会话 {r.sessionId}<div>{r.sid}</div></>},
                {title:'操作',render:(_,r)=>operations[r.operation??'observe']},
                {title:'结果', render:(_,r)=>desktopState(r)},
                {title:'记录 / 到期时间', render:(_,r)=>localTime(r.observedAt || r.expiresAt)},
            ]}/>}
        <Modal title={list.data?.supportsDesktopActions?'授权桌面操作':'授权一次桌面采样'} open={open} onCancel={()=>{if(!saving.current)setOpen(false);}} closable={!busy}
            mask={{closable:!busy}} destroyOnHidden footer={challenge
                ? <Space><Button onClick={()=>downloadJson('desktop-challenge.json',challenge)}>再次下载授权</Button><Button type="primary" onClick={()=>setOpen(false)}>完成</Button></Space>
                : <Space><Button disabled={busy} onClick={()=>setOpen(false)}>取消</Button><Button type="primary" disabled={!canIssue} loading={busy} onClick={issue}>生成并下载授权</Button></Space>}>
            {error && <Alert type="error" showIcon title={error}/>}
            {challenge ? <Space orientation="vertical">
                <Alert type="success" showIcon title="授权已生成" description={'有效至 '+localTime(challenge.expiresAt)}/>
                <Typography.Text>将授权文件交给登记的桌面用户，在同一会话中执行「{operations[operation]}」，再回到本页导入签名记录。</Typography.Text>
                {operation!=='observe'&&<Typography.Text>请在目标机输入受信任、可访问的发布中心 HTTPS 地址，以领取本次授权。</Typography.Text>}
                <Typography.Text code copyable>{'./nt-desktop-session.ps1 -Action '+operation+' -Policy ./desktop-policy.json -Challenge ./desktop-challenge.json'+(operation==='observe'?'':" -Server (Read-Host '发布中心 HTTPS 地址')")+' -OutputFile ./desktop-report.json'}</Typography.Text>
                {operation==='launch'&&<Typography.Text>程序启动后即可导入本次签名记录。保留工具窗口以记录退出状态。程序退出后，另发一次采样授权并导入其签名记录，可查看退出结果。</Typography.Text>}
                {operation==='enable_login'&&<Typography.Text>启用后显示「已启用，等待用户登录」。用户下次登录后可再次采样，查看程序的实际运行状态。</Typography.Text>}
            </Space> : <Form layout="vertical" disabled={busy}>
                <Form.Item label="计划中的目标资产"><Select aria-label="计划中的目标资产" value={target?.value} options={targets} onChange={id=>{setSelected(id);setEnrollment(undefined);setFingerprint('');}}/></Form.Item>
                {list.data?.supportsDesktopActions&&<Form.Item label="授权的桌面操作"><Select aria-label="授权的桌面操作" value={operation} onChange={setOperation}
                    options={Object.entries(operations).map(([value,label])=>({value,label}))}/></Form.Item>}
                <details style={{marginBottom:16}}><summary>首次使用：准备目标桌面</summary>
                    <Typography.Paragraph>将下列工具文件和策略模板保存到目标机的同一目录。在模板中填写经核准的程序绝对路径和 SHA-256，然后由目标用户在自己的交互桌面打开 PowerShell 7.2 或更高版本，运行登记命令。</Typography.Paragraph>
                    <Typography.Paragraph>如果 Windows 要求脚本签名，请使用组织已批准分发的工具版本。</Typography.Paragraph>
                    <Space wrap>
                        <a href={observerScript} download="nt-desktop-session.ps1">下载 PowerShell 工具</a>
                        <a href={observerSource} download="DesktopProcess.cs">下载进程检查组件</a>
                        {list.data?.supportsDesktopActions&&<><a href={loginTools} download="DesktopLogin.psm1">下载桌面软件模块</a>
                            <a href={desktopLauncher} download="nt-desktop-launch.ps1">下载登录启动工具</a></>}
                        <Button size="small" disabled={!target} onClick={()=>target && downloadJson('desktop-policy.json',{
                            projectId,planId:plan.id,assetId:target.value,snapshotSha256:plan.snapshotSha256,executablePath:'',executableSha256:'',
                        })}>下载此目标的策略模板</Button>
                    </Space>
                    <Typography.Paragraph code copyable>./nt-desktop-session.ps1 -Action enroll -Policy ./desktop-policy.json -OutputFile ./desktop-enrollment.json</Typography.Paragraph>
                </details>
                {list.data?.supportsDesktopActions&&target&&<details style={{marginBottom:16}}><summary>绿色软件、快捷方式和登录启动</summary>
                    <Typography.Paragraph>将固定计划的 ZIP 保存为 app.zip。下例以 app.exe 为入口，请按实际包内路径替换。将该文件的 SHA-256 和以下版本目录中的实际程序绝对路径写入目标用户的策略文件。</Typography.Paragraph>
                    <Typography.Paragraph code copyable>{'Join-Path $env:LOCALAPPDATA "NextTerminalDesktop/'+projectId+'/'+target.value+'/versions/'+plan.snapshot.artifact.sha256+'/app.exe"'}</Typography.Paragraph>
                    <Typography.Paragraph code copyable>{'Import-Module ./DesktopLogin.psm1\nInstall-DesktopPackage -PolicyPath ./desktop-policy.json -Archive ./app.zip -ArchiveSHA256 '+plan.snapshot.artifact.sha256+" -EntryPoint 'app.exe'"}</Typography.Paragraph>
                    <Typography.Paragraph>在目标用户的 PowerShell 中导入模块后，可创建快捷方式或检查登录启动设置。更换版本时，先安装新计划的 ZIP，再用新策略更新快捷方式。</Typography.Paragraph>
                    <Typography.Paragraph code copyable>New-DesktopShortcut -PolicyPath ./desktop-policy.json</Typography.Paragraph>
                    <Typography.Paragraph code copyable>Get-DesktopLogin -PolicyPath ./desktop-policy.json</Typography.Paragraph>
                    <Typography.Paragraph>目标用户可随时在本机撤销登录启动。</Typography.Paragraph>
                    <Typography.Paragraph code copyable>Disable-DesktopLogin -PolicyPath ./desktop-policy.json</Typography.Paragraph>
                </details>}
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
