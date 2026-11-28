import {useState} from 'react';
import {Alert,Button,Form,Input,Popconfirm,Select,Space,Table,Typography} from 'antd';
import {useMutation,useQuery} from '@tanstack/react-query';
import requests,{baseUrl} from '@/api/core/requests';
import {projectReleaseApi,type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import Modal from '@/pages/backend/BackendFormModal';

type Group={name:string;assets:string[]};
type Target={assetId:string;group:number;groupName:string;state:'pending'|'failed'|'succeeded';attempt:number;receiptId?:string};
type Batch={state:'active'|'paused'|'completed';gate:'installed'|'running';product?:string;expectedVersion?:string;scope?:string;executableSha256?:string;currentGroup:number;groupCount:number;version:number;targets:Target[]};
type Request={action:string;assetId?:string;groups?:Group[];gate?:string;product?:string;scope?:string;expectedVersion?:string;executableSha256?:string};

export default function DesktopBatchesPanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}){
    const {account}=useBackendRuntime();
    const path='/projects/'+projectId+'/plans/'+plan.id+'/desktop-batches';
    const list=useQuery({queryKey:['desktop-batches',account.id,projectId,plan.id],
        queryFn:()=>requests.get<{batch:Batch|null;canDeploy:boolean;canPause:boolean}>(path,{errorMode:'local'}),retry:false});
    const reviews=useQuery({queryKey:['project-release-reviews',account.id,projectId,plan.id],
        queryFn:()=>projectReleaseApi.planReviews(projectId,plan.id),enabled:!!list.data?.canDeploy,retry:false});
    const review=reviews.data?.items.find(x=>x.state==='approved'&&!x.expired&&!x.contextChanged&&x.requesterId===account.id&&x.snapshotSha256===plan.snapshotSha256);
    const allowed=!!list.data?.canDeploy&&!!reviews.data&&!reviews.error&&!list.error&&(!reviews.data.requireApproval||!!review);
    const batch=list.data?.batch;
    const assets=plan.targets.flatMap(t=>t.asset?[{value:t.asset.id,label:t.asset.name}]:[]);
    const [open,setOpen]=useState(false);
    const [groups,setGroups]=useState<Group[]>([]);
    const [gate,setGate]=useState<'installed'|'running'>('installed');
    const [product,setProduct]=useState(''),[version,setVersion]=useState(''),[scope,setScope]=useState('user'),[exe,setExe]=useState('');
    const allIds=groups.flatMap(g=>g.assets);
    const validGroups=allIds.length===assets.length&&new Set(allIds).size===assets.length&&groups.every(g=>g.name.trim()&&g.assets.length)&&new Set(groups.map(g=>g.name.trim())).size===groups.length;
    const validGate=gate==='running'?/^[a-f0-9]{64}$/.test(exe):/^[a-z][a-z0-9-]{0,47}$/.test(product)&&/^[0-9]{1,9}(\.[0-9]{1,9}){1,3}$/.test(version);
    const editGroup=(index:number,patch:Partial<Group>)=>setGroups(old=>old.map((g,i)=>i===index?{...g,...patch}:g));
    const start=()=>{setGroups(assets.length>1?[{name:'试点终端',assets:[assets[0].value]},{name:'其余终端',assets:assets.slice(1).map(a=>a.value)}]:[{name:'试点终端',assets:assets.map(a=>a.value)}]);setOpen(true)};
    const change=useMutation({mutationFn:(input:Request)=>requests.post(path,{...input,version:batch?.version??0,snapshotSha256:plan.snapshotSha256,reviewId:review?.id??''},{errorMode:'local'}),
        onSuccess:()=>setOpen(false),onSettled:()=>list.refetch()});
    const download=useMutation({mutationFn:async(id:string)=>{
        const params=new URLSearchParams({assetId:id});if(review)params.set('reviewId',review.id);
        const response=await fetch(baseUrl()+path+'/archive?'+params,{credentials:'same-origin',cache:'no-store'});
        if(!response.ok||response.headers.get('X-Artifact-SHA256')!==plan.snapshot.artifact.sha256)throw new Error('无法取得本组固定版本，请刷新批次和审批状态。');
        const blob=await response.blob();
        const hash=Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',await blob.arrayBuffer())),n=>n.toString(16).padStart(2,'0')).join('');
        if(hash!==plan.snapshot.artifact.sha256)throw new Error('下载内容的摘要与固定版本不匹配。');
        const url=URL.createObjectURL(blob);const link=document.createElement('a');link.href=url;link.download='desktop-'+id+'.zip';link.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
    }});
    const busy=change.isPending||download.isPending;
    const ready=batch?.targets.filter(t=>t.group===batch.currentGroup).every(t=>t.state==='succeeded');
    const error=list.error||reviews.error||change.error||download.error;
    return <Space orientation="vertical" style={{width:'100%',marginBlock:12}}>
        <Typography.Text strong>终端分批分发</Typography.Text>
        {error&&<Alert type="error" showIcon title={error.message}/>}
        {!batch&&<Typography.Text type="secondary">为固定计划的终端分组，先向试点组发放软件和授权。每台试点终端都有成功回执后，可放行下一组。</Typography.Text>}
        {list.data?.canDeploy&&reviews.data?.requireApproval&&!review&&<Typography.Text type="secondary">本计划需要当前申请人的有效审批才能放行终端。</Typography.Text>}
        <Space wrap>
            {!batch&&list.data?.canDeploy&&<Button disabled={!allowed||!assets.length} onClick={start}>设置终端批次</Button>}
            {batch&&<Typography.Text>{batch.state==='completed'?'已完成':batch.state==='paused'?'已暂停':'分发中'} · 第 {batch.currentGroup} / {batch.groupCount} 组</Typography.Text>}
            {batch?.state==='active'&&list.data?.canPause&&<Button size="small" disabled={busy} onClick={()=>change.mutate({action:'pause'})}>暂停发放</Button>}
            {batch?.state==='paused'&&list.data?.canDeploy&&<Button size="small" disabled={busy||!allowed} onClick={()=>change.mutate({action:'resume'})}>恢复发放</Button>}
            {batch?.state==='active'&&list.data?.canDeploy&&<Button size="small" disabled={busy||!ready||!allowed} onClick={()=>change.mutate({action:'advance'})}>{batch.currentGroup===batch.groupCount?'完成本计划分发':'放行下一组'}</Button>}
            <Button size="small" loading={list.isFetching} onClick={()=>void list.refetch()}>刷新回执</Button>
        </Space>
        {batch&&<>
            <Typography.Text type="secondary">{batch.gate==='running'?'放行依据为目标用户签名确认运行中的程序，SHA-256 '+batch.executableSha256:
                '放行依据为安装复核，软件 '+batch.product+'，版本 '+batch.expectedVersion+'，范围 '+(batch.scope==='user'?'当前用户':'整台机器')+'。'}</Typography.Text>
            <Table<Target> size="small" rowKey="assetId" dataSource={batch.targets} pagination={{pageSize:10}} columns={[
                {title:'批次',render:(_,t)=>t.group+' · '+t.groupName},{title:'终端',render:(_,t)=>assets.find(x=>x.value===t.assetId)?.label??'目标不可见'},
                {title:'回执',render:(_,t)=>t.state==='succeeded'?'已通过':t.state==='failed'?'失败，等待重试':t.group>batch.currentGroup?'尚未放行':'等待回执'},
                {title:'尝试',dataIndex:'attempt'},
                {title:'操作',render:(_,t)=>t.group===batch.currentGroup&&batch.state==='active'&&list.data?.canDeploy&&
                    (t.state==='pending'?<Button size="small" disabled={!allowed||busy} onClick={()=>download.mutate(t.assetId)}>下载此终端的制品</Button>:
                     t.state==='failed'?<Popconfirm title="重新为此终端收集回执？" onConfirm={()=>change.mutate({action:'retry',assetId:t.assetId})}><Button size="small" disabled={!allowed||busy}>重试此终端</Button></Popconfirm>:null)},
            ]}/>
        </>}
        <Modal title="设置终端批次" open={open} onCancel={()=>setOpen(false)} okText="固定分组并放行第一组" confirmLoading={change.isPending}
            okButtonProps={{disabled:!allowed||!validGroups||!validGate}} onOk={()=>change.mutate({action:'create',groups:groups.map(g=>({...g,name:g.name.trim()})),gate,
                ...(gate==='running'?{executableSha256:exe}:{product,scope,expectedVersion:version})})}>
            <Form layout="vertical">
                {change.error&&<Alert type="error" title={change.error.message}/>}
                <Form.Item label="每台终端需要的成功回执"><Select aria-label="每台终端需要的成功回执" value={gate} onChange={setGate} options={[{value:'installed',label:'软件已安装到指定版本'},{value:'running',label:'指定程序已在用户桌面运行'}]}/></Form.Item>
                {gate==='running'?<Form.Item label="程序文件 SHA-256"><Input aria-label="程序文件 SHA-256" value={exe} onChange={e=>setExe(e.target.value.trim().toLowerCase())}/></Form.Item>:<Space wrap>
                    <Form.Item label="本机策略的软件标识"><Input aria-label="本机策略的软件标识" value={product} onChange={e=>setProduct(e.target.value)}/></Form.Item>
                    <Form.Item label="期望版本"><Input aria-label="期望版本" value={version} placeholder="2.1.0" onChange={e=>setVersion(e.target.value)}/></Form.Item>
                    <Form.Item label="安装范围"><Select aria-label="安装范围" value={scope} onChange={setScope} options={[{value:'user',label:'当前用户'},{value:'machine',label:'整台机器'}]}/></Form.Item>
                </Space>}
                {groups.map((g,i)=><Form.Item key={i} label={'第 '+(i+1)+' 组'}>
                    <Space.Compact style={{width:'100%'}}><Input aria-label={'第 '+(i+1)+' 组名称'} style={{width:150}} maxLength={60} value={g.name} onChange={e=>editGroup(i,{name:e.target.value})}/>
                    <Select mode="multiple" aria-label={'第 '+(i+1)+' 组终端'} style={{flex:1}} value={g.assets}
                        options={assets.map(a=>({...a,disabled:groups.some((other,j)=>j!==i&&other.assets.includes(a.value))}))} onChange={ids=>editGroup(i,{assets:ids})}/>
                    <Button disabled={groups.length===1} onClick={()=>setGroups(old=>old.filter((_,j)=>j!==i))}>移除组</Button></Space.Compact>
                </Form.Item>)}
                <Space><Button disabled={groups.length>=assets.length} onClick={()=>setGroups(old=>[...old,{name:'第 '+(old.length+1)+' 组',assets:[]}])}>增加一组</Button>
                    <Typography.Text type="secondary">已分组 {allIds.length} / {assets.length} 台。移动终端时先从原组移除。</Typography.Text></Space>
            </Form>
        </Modal>
    </Space>;
}
