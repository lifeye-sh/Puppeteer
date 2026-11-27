import {useQuery} from '@tanstack/react-query';
import {Alert, Button, Spin, Table, Typography} from 'antd';
import {projectReleaseApi, type ProjectSecret} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';

const kinds = {environment:'环境变量',source:'项目来源',webhook:'Webhook',plan:'固定计划'};

export default function ProjectSecretReferences({projectId, secret}: {projectId: string; secret: ProjectSecret}) {
    const {account} = useBackendRuntime();
    const references = useQuery({
        queryKey:['project-secret-references',account.id,projectId,secret.id],
        queryFn:() => projectReleaseApi.secretReferences(projectId,secret.id),
        retry:false,
    });
    if (references.isPending) return <Spin description="正在读取当前引用…" size="small"><div style={{minHeight:45}}/></Spin>;
    if (references.error) return <Alert type="error" title={references.error.message} action={<Button onClick={() => void references.refetch()}>重试</Button>}/>;
    if (!references.data?.items.length) return <Typography.Paragraph type="secondary">当前没有已登记的引用。</Typography.Paragraph>;
    return <Table size="small" dataSource={references.data.items.map((item,key) => ({...item,key}))}
        pagination={{pageSize:5, showSizeChanger:false, hideOnSinglePage:true}} columns={[
            {title:'引用类型', render:(_,r) => kinds[r.kind]},
            {title:'引用位置', dataIndex:'label'},
            {title:'绑定版本', render:(_,r) => 'v'+r.version},
        ]}/>;
}
