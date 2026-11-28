import {lazy, Suspense, useState} from 'react';
import {Alert, Button, Drawer, Spin} from 'antd';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
const Chat = lazy(() => import('@/pages/backend/BackendAIPage'));
const prompt = '请根据我确认的部署单元元数据生成可审查的部署和运行环境准备草稿。分别列出环境准备、固定制品发布、健康检查和回退步骤；对缺失的版本、目录、账号、包摘要和运行参数列出待填写项。另外输出可粘贴到语言模板的 JSON 对象，仅使用 directory、entry、interpreter、user、group 等字符串及整数 port，Windows 专用运行时包可含 runtimeConsumerUnit 和 runtimeConsumerName。未知或不适用的参数省略，交由操作者填写。区分共享系统变更、可能需要重启的操作和应用发布。Windows 普通程序需要说明服务包装器；IIS 说明应用池、ACL 和模块要求。不要执行操作，不要把草稿称为已验证的部署脚本。';
export default function ProjectAIDraftPanel({unitId, disabled}: {unitId: string; disabled: boolean}) {
    const {capabilities} = useBackendRuntime();
    const [open, setOpen] = useState(false);
    if (capabilities.features['projects.ai-drafts']?.state !== 'available' || capabilities.features['ai.chat']?.state !== 'available') return null;
    return <>
        <Button disabled={disabled} onClick={() => setOpen(true)}>AI 协助准备方案</Button>
        <Drawer title="发布与环境准备草稿" open={open} size={1000} onClose={() => setOpen(false)} destroyOnHidden>
            <Alert type="info" showIcon title="预览并确认元数据后生成草稿" description="自动附加的上下文包含系统、架构、技术栈、部署方式及准备要求，不包含资产地址、密钥、路径或已有命令。草稿保存在个人对话历史，审核后再转为发布配置。"/>
            {open && <Suspense fallback={<Spin/>}><Chat key={unitId} embedded initialScope={{contextType: 'project-unit', contextId: unitId}} initialText={prompt}/></Suspense>}
        </Drawer>
    </>;
}
