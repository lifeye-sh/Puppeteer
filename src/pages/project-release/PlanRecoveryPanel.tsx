import {useState} from 'react';
import {Alert, Button, Collapse, Space, Table, Typography} from 'antd';
import {useMutation, useQuery} from '@tanstack/react-query';
import requests from '@/api/core/requests';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

interface Check {
    kind: string; runId: string; outcome: string; attempts: number; checkedAt: string;
}
interface Policy {
    enabled: boolean; version: number; configurationChanged: boolean; rollback: string; checks: Check[];
}
const labels: Record<string,string> = {
    checking: '正在向 Agent 读取回执', retry: '等待下次核验', receipt_confirmed: '已核实回执',
    configuration_drift: '计划配置发生变更', needs_review: '需要人工核验',
};

export default function PlanRecoveryPanel({projectId,planId}: {projectId:string; planId:string}) {
    const {account} = useBackendRuntime();
    const [open,setOpen] = useState(false);
    const path = '/projects/'+projectId+'/plans/'+planId+'/recovery-policy';
    const query = useQuery({queryKey:['project-recovery',account.id,projectId,planId], queryFn:()=>requests.get<Policy>(path,{errorMode:'local'}), enabled:open, retry:false, refetchInterval:open ? 15000 : false});
    const policy = query.data;
    const change = useMutation({mutationFn:(value:Policy)=>requests.put<Policy>(path,{enabled:!value.enabled,version:value.version},{errorMode:'local'}),onSuccess:()=>query.refetch()});
    return <Collapse onChange={keys=>setOpen(keys.length>0)} items={[{key:'recovery',label:'中断恢复与配置漂移',children:<Space orientation="vertical">
        {(query.error || change.error) && <Alert type="error" title={(query.error || change.error)?.message}/>}
        {policy && <>
            <Alert type={policy.configurationChanged?'warning':'info'} title={policy.configurationChanged?'当前配置已偏离计划快照':'当前配置与计划快照一致'}/>
            <Typography.Text>{policy.rollback==='previous_healthy'?'健康检查失败时，Agent 核对并恢复上个健康版本。首次发布按运行类型停止或移除失败实例。':'回滚通过已评审的历史版本计划执行。'}</Typography.Text>
            <Typography.Text>开启后，控制面会向 Agent 查询中断运行的回执。连续六次无法核实，或发现配置变更时，转交人工处理。</Typography.Text>
            <Button disabled={change.isPending || (!policy.enabled && policy.configurationChanged)} loading={change.isPending} onClick={()=>change.mutate(policy)}>{policy.enabled?'关闭自动续查':'开启自动续查'}</Button>
            <Table<Check> size="small" rowKey={r=>r.kind+r.runId} dataSource={policy.checks} pagination={{pageSize:5,hideOnSinglePage:true}} columns={[
                {title:'运行',dataIndex:'runId'},{title:'核验结果',render:(_,r)=>labels[r.outcome]??r.outcome},
                {title:'次数',dataIndex:'attempts'},{title:'最近核验',render:(_,r)=>new Date(r.checkedAt).toLocaleString()},
            ]}/>
        </>}
    </Space>}]}/>;
}
