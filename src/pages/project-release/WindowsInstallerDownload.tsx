import {useState} from 'react';
import {useMutation, useQuery} from '@tanstack/react-query';
import {Alert, Button, Select, Space, Typography} from 'antd';
import {baseUrl} from '@/api/core/requests';
import {projectReleaseApi, type ReleasePlanDetail} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

export default function WindowsInstallerDownload({projectId, plan}: {projectId: string; plan: ReleasePlanDetail}) {
    const {account} = useBackendRuntime();
    const [selected, select] = useState<string>();
    const {unit, variables} = plan.snapshot;
    const eligible = !plan.configurationChanged && !plan.snapshotRedacted && !variables?.length &&
        unit.targetOS === 'windows' && ['desktop', 'files'].includes(unit.mode);
    const targets = plan.targets.flatMap(t => t.asset ? [{value: t.asset.id, label: t.asset.name}] : []);
    const asset = targets.find(t => t.value === selected)?.value ?? targets[0]?.value;
    const reviews = useQuery({
        queryKey: ['project-release-reviews', account.id, projectId, plan.id],
        queryFn: () => projectReleaseApi.planReviews(projectId, plan.id),
        enabled: eligible, retry: false, refetchInterval: 15000,
    });
    const approval = reviews.data?.items.find(r => r.state === 'approved' && !r.expired && !r.contextChanged &&
        r.requesterId === account.id && r.snapshotSha256 === plan.snapshotSha256);
    const download = useMutation({mutationFn: async () => {
        if (!asset) throw new Error('请选择目标资产。');
        const query = new URLSearchParams({assetId: asset});
        if (reviews.data?.requireApproval && approval) query.set('reviewId', approval.id);
        const response=await fetch(baseUrl()+`/projects/${projectId}/plans/${plan.id}/windows-installer-definition?${query}`,{credentials:'same-origin',cache:'no-store'});
        if(!response.ok||!response.headers.get('Content-Type')?.includes('application/json'))throw new Error('无法获取有效的安装定义，请核对权限及审批。');
        const blob=await response.blob();
        const definition=JSON.parse(await blob.text()) as {format:string;planId:string;assetId:string;snapshotSha256:string};
        if (definition.format !== 'nt-windows-installer-v1' || definition.planId !== plan.id ||
            definition.assetId !== asset || definition.snapshotSha256 !== plan.snapshotSha256) throw new Error('安装定义与当前计划或目标资产不匹配。');
        const url = URL.createObjectURL(blob);
        const link = document.createElement('a');
        link.href = url;
        link.download = `nt-installer-${plan.id}-${asset}.json`;
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
    }});
    if (!eligible || !targets.length || !reviews.data?.canRequest) return null;
    return <Space orientation="vertical" style={{marginBlock: 12}}>
        <Space wrap>
            <Select aria-label="安装目标资产" value={asset} onChange={select} options={targets} style={{minWidth: 150}}/>
            <Button loading={download.isPending} disabled={reviews.data.requireApproval && !approval}
                onClick={() => download.mutate()}>下载 Windows 安装定义</Button>
        </Space>
        <Typography.Text type="secondary">{reviews.data.requireApproval && !approval ? '此环境需要当前申请人的有效审批。' :
            '在目标机上，使用此定义和固定的制品 ZIP，按本机策略执行安装、升级或卸载等操作。'}</Typography.Text>
        {download.isError && <Alert type="error" showIcon title={download.error.message}/>}
    </Space>;
}
