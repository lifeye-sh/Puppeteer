import {useRef,useState} from 'react';
import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Space, Table, Typography} from 'antd';
import requests from '@/api/core/requests';
import {type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {describeInstallerObservation, type InstallerJournal} from './installer-observation';

type Observation = {
    id: string;
    source: 'operator_import';
    version: number;
    importedAt: string;
    journal: InstallerJournal;
};
type ObservationList = {items: Observation[]; canImport: boolean; supportsManualHandoff?: boolean; supportsManualUninstall?: boolean};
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
        if(!file||!list.data?.canImport||list.error||busy)return;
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
        {list.data?.supportsManualUninstall && list.data.canImport && !list.error && <details>
            <summary>如何登记人工卸载</summary>
            <ol>
                <li>下载此目标的 Windows 安装定义。在目标机按本机批准的策略执行 <code>uninstall</code>，将生成的交接记录通过「导入 journal JSON」登记。</li>
                <li>看到「等待人工卸载」后，由目标机操作员完成卸载向导。</li>
                <li>使用原定义和策略执行 <code>reconcile</code>，导入复核记录后查看结果。若放弃卸载，先退出向导，再执行 <code>cancel-handoff</code> 并导入取消记录。</li>
            </ol>
        </details>}
        <Space>{list.data?.canImport&&!list.error&&<Button loading={busy} onClick={()=>chooser.current?.click()}>导入 journal JSON</Button>}<Button size="small" onClick={()=>void list.refetch()}>刷新</Button></Space>
        {list.data?.canImport&&!list.error&&<input ref={chooser} type="file" accept=".json,application/json" hidden onChange={e=>void upload(e.target.files?.[0])}/>}
        {(list.error||error)&&<Alert type="error" title={error||list.error?.message}/>}
        {list.data&&!list.error&&<Table<Observation> size="small" rowKey="id" pagination={{pageSize:5}} dataSource={list.data.items} columns={[
            {title:'目标资产',render:(_,r)=>plan.targets.find(t=>t.asset?.id===r.journal.assetId)?.asset?.name??r.journal.assetId},
            {title:'软件与操作',render:(_,r)=>r.journal.product+' · '+(actions[r.journal.action]??r.journal.action)},
            {title:'本机报告',render:(_,r)=><Space orientation="vertical" size={0}>
                <span>{describeInstallerObservation(r.journal).status}</span>
                {r.journal.state.startsWith('manual_') && <Typography.Text type="secondary">交接前版本：{r.journal.previousVersion || (r.journal.action==='install'?'未安装':'未记录')}</Typography.Text>}
                {r.journal.rebootRequestedAt&&<span>已登记重启请求</span>}
            </Space>},
            {title:'目标 / 检测结果',render:(_,r)=>{
                const {target,detection}=describeInstallerObservation(r.journal);
                return `${target} / ${detection}`;
            }},
            {title:'登记时间',render:(_,r)=>new Date(r.importedAt).toLocaleString()},
        ]}/>}
    </Space>;
}
