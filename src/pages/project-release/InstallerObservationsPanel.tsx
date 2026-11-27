import {useRef,useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Space, Table, Typography} from 'antd';
import requests from '@/api/core/requests';
import {type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

type Observation = {
    id: string;
    source: 'operator_import';
    version: number;
    importedAt: string;
    journal: {
        assetId: string;
        product: string;
        scope: string;
        action: string;
        state: string;
        expectedVersion: string;
        previousVersion?: string | null;
        detectedVersion?: string | null;
        rebootRequestedAt?: string;
    };
};
type ObservationList = {items: Observation[]; canImport: boolean; supportsManualHandoff?: boolean};
const statuses: Record<string, string> = {
    running: '安装程序运行中',
    failed_to_start: '启动失败',
    reboot_pending: '等待重启复核',
    verifying: '等待检测',
    succeeded: '复核成功',
    failed: '安装程序失败',
    detection_failed: '检测不符',
    recovered_by_detection: '中断后经检测恢复',
    manual_required: '已交接，等待人工操作',
    manual_verified: '已检测到目标安装版本',
    manual_cancelled: '已取消人工交接',
};
const actions:Record<string,string>={install:'安装',upgrade:'升级',repair:'修复',uninstall:'卸载',downgrade:'降级'};
export default function InstallerObservationsPanel({projectId,plan}:{projectId:string;plan:ReleasePlanDetail}){
    const {account}=useBackendRuntime();
    const path='/projects/'+projectId+'/plans/'+plan.id+'/windows-installer-observations';
    const eligible=plan.snapshot.unit.targetOS==='windows'&&['files','desktop'].includes(plan.snapshot.unit.mode)&&!plan.snapshot.variables?.length;
    const list=useQuery({queryKey:['installer-observations',account.id,projectId,plan.id],queryFn:()=>requests.get<ObservationList>(path,{errorMode:'local'}),enabled:eligible&&!plan.snapshotRedacted,retry:false});
    const chooser=useRef<HTMLInputElement>(null);
    const [busy,setBusy]=useState(false);
    const [error,setError]=useState('');
    if(!eligible||plan.snapshotRedacted)return null;
    const upload=async(file?:File)=>{
        if(!file)return;
        setBusy(true);setError('');
        try{
            if(file.size>8192)throw new Error('请选择 8 KiB 以内的安装 journal JSON。');
            const value=JSON.parse(await file.text());
            await requests.post<Observation>(path,value,{errorMode:'local'});
            await list.refetch();
        }catch(e){setError(e instanceof Error?e.message:'导入失败');}
        finally{setBusy(false);if(chooser.current)chooser.current.value='';}
    };
    return <Space orientation="vertical" style={{width:'100%'}}>
        <Typography.Text strong>本机安装结果登记</Typography.Text>
        <Typography.Text type="secondary">记录来源为操作员导入的本机 journal。首次登记须在定义有效期内。重启后可继续导入同一次运行的复核结果。</Typography.Text>
        {list.data?.supportsManualHandoff && list.data.canImport && !list.error && <Typography.Text type="secondary">
            使用 EXE 向导时，请先导入交接记录，再在目标机操作。完成后导入 <code>reconcile</code> 的版本复核记录。放弃向导时可导入 <code>cancel-handoff</code> 的取消记录。
        </Typography.Text>}
        <Space>{list.data?.canImport&&!list.error&&<Button loading={busy} onClick={()=>chooser.current?.click()}>导入 journal JSON</Button>}<Button size="small" onClick={()=>void list.refetch()}>刷新</Button></Space>
        <input ref={chooser} type="file" accept=".json,application/json" hidden onChange={e=>void upload(e.target.files?.[0])}/>
        {(list.error||error)&&<Alert type="error" title={error||list.error?.message}/>}
        {list.data&&!list.error&&<Table<Observation> size="small" rowKey="id" pagination={{pageSize:5}} dataSource={list.data.items} columns={[
            {title:'目标资产',render:(_,r)=>plan.targets.find(t=>t.asset?.id===r.journal.assetId)?.asset?.name??r.journal.assetId},
            {title:'软件与操作',render:(_,r)=>r.journal.product+' · '+actions[r.journal.action]},
            {title:'本机报告',render:(_,r)=><Space orientation="vertical" size={0}>
                <span>{statuses[r.journal.state]??r.journal.state}</span>
                {r.journal.state.startsWith('manual_') && <Typography.Text type="secondary">交接前版本：{r.journal.previousVersion ?? '未安装'}</Typography.Text>}
                {r.journal.state === 'manual_verified' && <Typography.Text type="secondary">桌面应用运行状态未知</Typography.Text>}
                {r.journal.rebootRequestedAt&&<span>已登记重启请求</span>}
            </Space>},
            {title:'期望 / 检测版本',render:(_,r)=>r.journal.expectedVersion+' / '+(r.journal.detectedVersion??'—')},
            {title:'登记时间',render:(_,r)=>new Date(r.importedAt).toLocaleString()},
        ]}/>}
    </Space>;
}
