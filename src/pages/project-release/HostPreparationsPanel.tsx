import {useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Popconfirm, Select, Space, Table, Typography} from 'antd';
import {projectReleaseApi, type HostPreparation, type HostSource, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

const labels: Record<string,string> = {pending:'待独立审批',approved:'已批准',rejected:'已拒绝',cancelled:'已取消',running:'已发起执行',waiting_restart:'等待主机重启，随后重检',unknown:'结果未知，请重检',succeeded:'已验证就绪',failed:'未执行或来源不可用'};
const sourceLabel = (s:HostSource) => [s.package,s.version,s.kind==='windows-feature'?'Windows 组件存储':s.kind==='windows-runtime-msi'?'本机签名 MSI':'本机固定 DEB'].filter(Boolean).join(' · ');

export default function HostPreparationsPanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}){
    const {account}=useBackendRuntime();
    const [asset,setAsset]=useState<string>();
    const [chosen,setChosen]=useState<string>();
    const [busy,setBusy]=useState(false);
    const [error,setError]=useState('');
    const [key,setKey]=useState(()=>crypto.randomUUID());
    const access=useQuery({queryKey:['host-prep-access',account.id,projectId,plan.snapshot.environment.id],queryFn:()=>projectReleaseApi.environmentAccess(projectId,plan.snapshot.environment.id),retry:false,refetchInterval:15000});
    const view=useQuery({queryKey:['host-preparations',account.id,projectId,plan.id,asset],queryFn:()=>projectReleaseApi.hostPreparations(projectId,plan.id,asset!),enabled:!!asset&&!!(access.data?.prepare||access.data?.approve),retry:false,refetchInterval:15000});
    const run=async(fn:()=>Promise<unknown>)=>{if(busy)return;setBusy(true);setError('');try{await fn();await view.refetch();}catch(e){setError((e as Error).message);await view.refetch();}finally{setBusy(false);}};
    const sources=view.data?.sources??[];
    const source=sources.find(s=>JSON.stringify(s)===chosen);
    if(!access.data?.prepare&&!access.data?.approve)return null;
    const action=(r:HostPreparation,op:'approve'|'reject'|'cancel'|'apply'|'check')=>run(()=>projectReleaseApi.hostPreparationAction(projectId,r,op));
    return <Space direction="vertical" style={{width:'100%',marginTop:16}}>
        <Typography.Title level={5}>主机共享环境准备</Typography.Title>
        <Typography.Text>组件由目标 Agent 管理员授权，安装会影响整台主机。准备计划需独立审批；需要重启时由运维安排，再从此处重检。</Typography.Text>
        <Select style={{minWidth:240}} placeholder="选择目标资产" value={asset} disabled={busy} onChange={v=>{setAsset(v);setChosen(undefined);setError('');setKey(crypto.randomUUID());}} options={plan.targets.flatMap(t=>t.asset?[{value:t.asset.id,label:t.asset.name}]:[])}/>
        {(error||view.error)&&<Alert type="error" title={error||view.error?.message}/>}
        {asset&&view.data&&<>
            {access.data?.prepare&&<Space wrap>
                <Select style={{minWidth:290}} value={source?chosen:undefined} disabled={busy||!sources.length} placeholder={view.data.online?'选择本机已授权的组件来源':'Agent 离线'} options={sources.map(s=>({value:JSON.stringify(s),label:sourceLabel(s)}))} onChange={v=>{setChosen(v);setKey(crypto.randomUUID());}}/>
                <Button disabled={busy||!source||plan.configurationChanged} onClick={()=>void run(async()=>{await projectReleaseApi.createHostPreparation(projectId,plan.id,asset,source!,key);setKey(crypto.randomUUID());})}>创建准备计划</Button>
                {source?.sha256&&<Typography.Text copyable>{source.sha256}</Typography.Text>}
            </Space>}
            <Table rowKey="id" size="small" dataSource={view.data.items} pagination={{pageSize:5}} columns={[
                {title:'主机组件和固定来源',render:(_,r)=><><div>{sourceLabel(r.scope)}</div>{r.scope.sha256&&<Typography.Text copyable>{r.scope.sha256}</Typography.Text>}</>},
                {title:'状态',render:(_,r)=>labels[r.state]??r.state},
                {title:'准备计划摘要',render:(_,r)=><Typography.Text copyable>{r.digest}</Typography.Text>},
                {title:'操作',render:(_,r)=><Space wrap>
                    {r.state==='pending'&&!r.mine&&access.data?.approve&&<><Popconfirm title="批准此资产的共享组件和来源？" onConfirm={()=>action(r,'approve')}><Button disabled={busy||plan.configurationChanged}>批准</Button></Popconfirm><Button disabled={busy} onClick={()=>void action(r,'reject')}>拒绝</Button></>}
                    {r.mine&&['pending','approved'].includes(r.state)&&<Button disabled={busy} onClick={()=>void action(r,'cancel')}>取消</Button>}
                    {r.mine&&r.state==='approved'&&<Popconfirm title="在整台主机执行已批准的准备计划？" onConfirm={()=>action(r,'apply')}><Button disabled={busy||!view.data?.online||plan.configurationChanged}>执行准备</Button></Popconfirm>}
                    {access.data?.prepare&&['running','waiting_restart','unknown'].includes(r.state)&&<Button disabled={busy||!view.data?.online} onClick={()=>void action(r,'check')}>只读重检</Button>}
                </Space>},
            ]}/>
        </>}
    </Space>;
}
