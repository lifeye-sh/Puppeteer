import {useState} from 'react';
import {Alert, Button, Form, Input, Pagination, Select, Space, Spin} from 'antd';
import {useQuery} from '@tanstack/react-query';
import {Link, useNavigate} from 'react-router-dom';
import {projectReleaseApi, projectRoleLabels, type ProjectConfiguration} from '@/api/project-release-api';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import {workspaceEntries} from '../project-release/ProjectWorkspaceNavigation';
import {manual} from '../help/manual';
import Modal from './BackendFormModal';
import {matchReleaseChoice, matchReleaseUnit, namedReleasePlan, releaseNextStep, releasePlatformNotes, releaseStartPath} from './release-assistance';
import {releaseGuide} from './release-guide';

export type ReleaseRequest = {mode: 'guide' | 'prepare'; prompt: string; projectId?: string; unitId?: string};
const manualPath = '/help?' + new URLSearchParams({topic: '发布计划、审批、执行与回退', section: '把测试版本发布到指定主机'});

export default function ProjectReleaseAssistant({request, onClose, onFollow}: {
    request: ReleaseRequest; onClose: () => void; onFollow: () => void;
}) {
    const {account, capabilities} = useBackendRuntime();
    const [prepare, setPrepare] = useState(request.mode === 'prepare');
    const guide = releaseGuide(request.prompt, manual);
    const permitted = account.actions?.includes('project.manage') && capabilities.features['projects.manage']?.state === 'available'
        && capabilities.features['projects.configure']?.state === 'available';
    return <Modal open title="小P · 跨平台发布助手" footer={null} width={650} onCancel={onClose}>
        <Space orientation="vertical" size="middle" style={{width: '100%'}}>
            {(!prepare || !permitted) && <>
                {guide && <strong>{guide.title}</strong>}
                <ol style={{paddingInlineStart: 22, margin: 0, lineHeight: 1.9}}>
                    {guide ? guide.steps.map((step, i) => <li key={i}>{step}</li>) : <>
                    <li>在项目里准备应用组件和环境。每种目标系统、架构和部署方式使用对应的部署单元。</li>
                    <li>上传或导入对应平台的制品，固定版本组合，再核对单元的运行配置和目标主机。</li>
                    <li>预览发布计划并核对制品摘要、环境和目标。保存后完成适用的预检和审批，再确认执行并查看结果。</li>
                    </>}
                </ol>
                {!guide && <div>例如，同一组件发布到 Linux 的 systemd 和 Windows 服务时，需要逐个核对各自的入口、运行账号和健康检查。</div>}
                <Link to={guide?.href ?? manualPath} onClick={onFollow}>查看发布操作手册</Link>
                {permitted && <Button type="primary" onClick={() => setPrepare(true)}>选择项目并准备发布</Button>}
            </>}
            {!permitted && <Alert type="info" title="当前账号或实例未开放项目工作台，可以先查看发布流程。"/>}
            {permitted && prepare && <ProjectPicker request={request} onFollow={onFollow}/>}
        </Space>
    </Modal>;
}

function ProjectPicker({request, onFollow}: {request: ReleaseRequest; onFollow: () => void}) {
    const {account} = useBackendRuntime();
    const [search, setSearch] = useState('');
    const [page, setPage] = useState(1);
    const [picked, setPicked] = useState<string | undefined>(request.projectId);
    const list = useQuery({
        queryKey: ['project-release-projects', account.id, page, 'active', search],
        queryFn: () => projectReleaseApi.list(page, 'active', search), retry: false,
    });
    const items = list.isError ? [] : list.data?.items ?? [];
    const matched = !search && list.data?.total === items.length ? matchReleaseChoice(request.prompt, items) : undefined;
    const id = picked ?? matched?.id ?? '';
    const config = useQuery({
        queryKey: ['project-release-configuration', account.id, id],
        enabled: !!id && /^[A-Za-z0-9_-]{1,100}$/.test(id),
        queryFn: () => projectReleaseApi.configuration(id), retry: false, refetchInterval: 15000,
    });
    const data = !config.isError && config.data?.project.id === id ? config.data : undefined;
    const options = items.map(p => ({value: p.id, label: p.name + ' · ' + p.slug}));
    if (data && !items.some(p => p.id === id)) options.unshift({value: id, label: data.project.name + ' · ' + data.project.slug});
    return <Form layout="vertical" component="div">
        <Form.Item label="发布项目" extra={list.data && list.data.total > 30 ? <Pagination simple current={page}
            pageSize={30} total={list.data.total} onChange={p => {setPage(p); setPicked('');}}/> : undefined}>
            <Select aria-label="发布项目" placeholder="选择项目或输入名称搜索" style={{width: '100%'}}
                value={id || undefined} options={options} loading={list.isFetching}
                showSearch={{filterOption: false, onSearch: value => {setSearch(value.slice(0, 120)); setPage(1);}}}
                onChange={value => setPicked(value)}/>
        </Form.Item>
        {list.isError && <Alert type="error" title="无法读取项目列表" description={list.error.message}
            action={<Button onClick={() => void list.refetch()}>重试</Button>}/>}
        {list.isSuccess && !items.length && !id && <Alert type="info" title={search ? '没有匹配的项目' : '还没有可用项目'}
            action={<Link to="/projects" onClick={onFollow}>打开我的项目</Link>}/>}
        {id && config.isLoading && <Spin description="正在读取项目配置"/>}
        {id && !config.isLoading && !data && <Alert type="error" title="无法读取所选项目，请重新选择或刷新。"
            description={config.error?.message}/>}
        {data && <ReleaseFields key={data.project.id} data={data} prompt={request.prompt}
            initialUnit={request.projectId === data.project.id ? request.unitId : undefined} onFollow={onFollow}/>}
    </Form>;
}

function ReleaseFields({data, prompt, initialUnit, onFollow}: {
    data: ProjectConfiguration; prompt: string; initialUnit?: string; onFollow: () => void;
}) {
    const {account, capabilities} = useBackendRuntime();
    const navigate = useNavigate();
    const {project, units, components, environments} = data;
    const [pickedUnit, setPickedUnit] = useState(prompt.trim() ? matchReleaseUnit(prompt, units, environments, components)?.id : initialUnit);
    const unit = units.find(u => u.id === pickedUnit);
    const [pickedVersion, setPickedVersion] = useState<string>();
    const [planName, setPlanName] = useState(() => namedReleasePlan(prompt));
    const recommended = releaseNextStep(data, account.id, unit?.id);
    const available = (feature: string) => capabilities.features[feature]?.state === 'available';
    const checkTargets = !!unit && recommended.params.start === '1' && available('projects.targets');
    const targets = useQuery({
        queryKey: ['project-release-targets', account.id, project.id, unit?.id],
        queryFn: () => projectReleaseApi.targets(project.id, unit!.id), retry: false, enabled: checkTargets,
    });
    const needsTargets = checkTargets && targets.isSuccess && !targets.data.items.length && targets.data.canEdit;
    const next = needsTargets && unit ? {view: 'targets', label: '绑定目标资产', detail: '此单元还没有绑定目标，请先在项目中核对并绑定本次发布的主机。', params: {unitId: unit.id} as Record<string, string>} : recommended;
    const entry = workspaceEntries.find(e => e.view === next.view);
    const canOpen = !!entry && (!entry.feature || available(entry.feature));
    const start = next.view === 'releases' && next.params.start === '1';
    const versions = useQuery({
        queryKey: ['project-release-versions', account.id, project.id],
        queryFn: () => projectReleaseApi.versions(project.id), retry: false,
        enabled: start && canOpen && available('projects.versions'),
    });
    const choices = versions.isError ? [] : versions.data?.items ?? [];
    const versionId = pickedVersion ?? matchReleaseChoice(prompt, choices)?.id;
    const validVersion = !versionId || choices.some(v => v.id === versionId);
    const invalidName = !!planName.trim() && !/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(planName.trim());
    const mustChooseUnit = start && units.length > 0 && !unit;
    const staleUnit = !!pickedUnit && !unit && units.length > 0;
    const plansPath = '/projects/' + encodeURIComponent(project.id) + '?view=releases';
    const follow = () => {
        let path = start ? releaseStartPath(project.id, unit, versionId || undefined)
            : '/projects/' + encodeURIComponent(project.id) + '?' + new URLSearchParams({view: next.view, ...next.params});
        if (start && !versionId) path += '&version=';
        navigate(path, {state: start && planName.trim() ? {releasePlanName: planName.trim()} : undefined});
        onFollow();
    };
    return <>
        <p>{project.name} · {projectRoleLabels[project.accessRole]}{project.archived && ' · 已归档'}</p>
        {units.length > 0 && <Form.Item label="部署单元">
            <Select aria-label="部署单元" placeholder="选择环境和目标平台" value={unit?.id}
                onChange={setPickedUnit} options={units.map(u => ({value: u.id, label: [
                    u.name, environments.find(e => e.id === u.environmentId)?.name, u.targetOS + '/' + u.targetArch, u.mode,
                ].filter(Boolean).join(' · ')}))}/>
        </Form.Item>}
        {staleUnit && <Alert type="warning" title="原部署单元已不可用，请重新核对项目配置。"/>}
        {unit && <p>{components.find(c => c.id === unit.componentId)?.name} · {releasePlatformNotes(unit)}</p>}
        {checkTargets && targets.isSuccess && <p>已绑定 {targets.data.items.length} 个目标，可查看 {targets.data.items.filter(item => item.asset).length} 个。</p>}
        {checkTargets && targets.isError && <Alert type="warning" title="无法读取目标状态，请在发布工作台重新核对。" action={<Button onClick={() => void targets.refetch()}>重试</Button>}/>}
        {start && canOpen && <>
            {available('projects.versions') && <Form.Item label="版本组合">
                <Select aria-label="版本组合" allowClear value={validVersion ? versionId || undefined : undefined}
                    onChange={id => setPickedVersion(id ?? '')} loading={versions.isFetching} placeholder="选择版本，或在工作台核对"
                    options={choices.map(v => ({value: v.id, label: v.name}))}/>
                {!validVersion && <span role="status">原版本已不可用，请重新选择。</span>}
                {versions.isError && <Alert type="error" title="版本组合读取失败" description={versions.error.message}
                    action={<Button onClick={() => void versions.refetch()}>重试</Button>}/>}
            </Form.Item>}
            <Form.Item label="计划标识（可选）" validateStatus={invalidName ? 'error' : undefined}
                help={invalidName ? '以字母或数字开头，可使用点、下划线和连字符，最多 64 位。' : undefined}>
                <Input aria-label="计划标识" maxLength={64} value={planName} onChange={e => setPlanName(e.target.value)} placeholder="例如 api-test-1.0.0"/>
            </Form.Item>
        </>}
        <Alert type="info" showIcon title={next.detail}/>
        <Space wrap style={{marginTop: 12}}>
            {canOpen ? <Button type="primary" disabled={mustChooseUnit || staleUnit || (start && (invalidName || !validVersion))}
                onClick={follow}>{next.label}</Button> : <span>当前实例未开放此步骤。</span>}
            {available('projects.plans') && <>
                {(next.view !== 'releases' || start) && <Link to={plansPath} onClick={onFollow}>查看已有计划</Link>}
                <Link to={plansPath + '&tab=history'} onClick={onFollow}>查看发布记录</Link>
            </>}
            <Link to={manualPath} onClick={onFollow}>查看发布操作手册</Link>
        </Space>
    </>;
}
