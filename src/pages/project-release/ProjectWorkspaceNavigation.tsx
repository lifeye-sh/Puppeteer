import {useEffect, useRef, useState} from 'react';
import {Input, Modal, type InputRef} from 'antd';
import {Check, ChevronDown, Menu, Search} from 'lucide-react';
import {Link} from 'react-router-dom';

export interface WorkspaceEntry {
    view: string;
    label: string;
    group: string;
    keyword?: string;
    feature?: string;
    owner?: boolean;
}

export const workspaceEntries: WorkspaceEntry[] = [
    {view: 'overview', label: '项目概览', group: '概览', keyword: '刷新配置 最近发布 待我审批'},
    {view: 'components', label: '组件', group: '应用与版本'},
    {view: 'sources', label: '项目来源', group: '应用与版本', keyword: '仓库 导入 GitHub Jenkins', feature: 'projects.sources'},
    {view: 'builds', label: '构建记录', group: '应用与版本', feature: 'projects.builds'},
    {view: 'artifacts', label: '项目制品', group: '应用与版本', keyword: '发布包 上传 下载', feature: 'projects.artifacts'},
    {view: 'versions', label: '版本组合', group: '应用与版本', feature: 'projects.versions'},
    {view: 'environments', label: '环境', group: '环境与部署'},
    {view: 'units', label: '部署单元', group: '环境与部署'},
    {view: 'targets', label: '目标资产', group: '环境与部署', keyword: '主机 服务器 绑定', feature: 'projects.targets'},
    {view: 'runtime', label: '运行配置', group: '环境与部署', keyword: '运行参数 语言模板 AI', feature: 'projects.runtime'},
    {view: 'unit-artifact', label: '制品引用', group: '环境与部署', feature: 'projects.artifact-selection'},
    {view: 'variables', label: '环境变量', group: '环境与部署', feature: 'projects.variables'},
    {view: 'environment-access', label: '环境权限', group: '环境与部署', feature: 'projects.environment-policy'},
    {view: 'releases', label: '发布工作区', group: '发布', keyword: '发布计划 发布记录 发起发布 审批 预检 回滚 执行', feature: 'projects.plans'},
    {view: 'rollouts', label: '分批发布', group: '发布', keyword: '多组件滚动 批次', feature: 'projects.rollouts'},
    {view: 'schedules', label: '定时晋级', group: '发布', owner: true, feature: 'projects.plan-schedules'},
    {view: 'webhooks', label: '发布计划 Webhook', group: '发布', owner: true, feature: 'projects.plan-webhooks'},
    {view: 'members', label: '项目成员', group: '项目设置', owner: true, feature: 'projects.members'},
    {view: 'secrets', label: '项目密钥', group: '项目设置', feature: 'projects.variables'},
    {view: 'external', label: '外部凭据', group: '项目设置', keyword: 'GitHub Jenkins 访问令牌', feature: 'projects.variables'},
    {view: 'grants', label: '服务客户端授权', group: '项目设置', keyword: 'OAuth', owner: true, feature: 'projects.plan-service-grants'},
];

export default function ProjectWorkspaceNavigation({entries, active}: {entries: WorkspaceEntry[]; active: string}) {
    const [openGroup, setOpenGroup] = useState<string>();
    const [searchOpen, setSearchOpen] = useState(false);
    const [query, setQuery] = useState('');
    const nav = useRef<HTMLElement>(null);
    const input = useRef<InputRef>(null);
    const results = useRef<HTMLDivElement>(null);
    const current = entries.find(entry => entry.view === active);
    const groups = [...new Set(entries.map(entry => entry.group))];
    const normalize = (value: string) => value.replace(/\s+/g, '').toLowerCase();
    const term = normalize(query);
    const matches = entries.filter(entry => [entry.label, entry.group, entry.keyword].some(text => text && normalize(text).includes(term)));

    useEffect(() => {
        if (!openGroup) return;
        const dismiss = (event: PointerEvent) => {
            if (!nav.current?.contains(event.target as Node)) setOpenGroup(undefined);
        };
        document.addEventListener('pointerdown', dismiss);
        return () => document.removeEventListener('pointerdown', dismiss);
    }, [openGroup]);

    const openSearch = () => {
        setOpenGroup(undefined);
        setQuery('');
        setSearchOpen(true);
    };
    const link = (entry: WorkspaceEntry, showCheck = false) => <Link key={entry.view} to={'?view=' + entry.view}
        aria-current={entry.view === active ? 'page' : undefined} onClick={() => {setOpenGroup(undefined); setSearchOpen(false);}}>
        {entry.label}{showCheck && entry.view === active && <Check size={15} aria-hidden="true"/>}
    </Link>;
    return <nav ref={nav} className="pr-project-nav" aria-label="项目导航">
        <div className="pr-project-groups">
            {groups.map(group => {
                const items = entries.filter(entry => entry.group === group);
                if (group === '概览') return <Link key={group} className="pr-project-tab" to="?view=overview"
                    aria-current={active === 'overview' ? 'page' : undefined}>概览</Link>;
                const expanded = openGroup === group;
                const popupId = 'pr-menu-' + items[0].view;
                return <div key={group} className="pr-project-group" onBlur={event => {
                    if (!event.currentTarget.contains(event.relatedTarget)) setOpenGroup(g => g === group ? undefined : g);
                }} onKeyDown={event => {
                    if (event.key === 'Escape' && expanded) {
                        event.preventDefault();
                        event.currentTarget.querySelector('button')?.focus();
                        setOpenGroup(undefined);
                    }
                }}>
                    <button type="button" className="pr-project-tab" aria-current={current?.group === group ? 'true' : undefined}
                        aria-expanded={expanded} aria-controls={expanded ? popupId : undefined} onClick={() => setOpenGroup(expanded ? undefined : group)}
                        onKeyDown={event => {
                            if (event.key !== 'ArrowDown') return;
                            event.preventDefault();
                            const parent = event.currentTarget.parentElement;
                            setOpenGroup(group);
                            requestAnimationFrame(() => parent?.querySelector('a')?.focus());
                        }}>
                        {group}<ChevronDown aria-hidden="true" size={14}/>
                    </button>
                    {expanded && <ul className="pr-project-popover" id={popupId} aria-label={group}>
                        {items.map(entry => <li key={entry.view}>{link(entry, true)}</li>)}
                    </ul>}
                </div>;
            })}
        </div>
        <button type="button" className="pr-project-find" onClick={openSearch} aria-haspopup="dialog">
            <Search size={16} aria-hidden="true"/>查找功能
        </button>
        <button type="button" className="pr-project-switch" aria-label="项目导航" aria-haspopup="dialog" onClick={openSearch}>
            <span><Menu size={16} aria-hidden="true"/>{current?.label ?? '项目导航'}</span><ChevronDown size={16} aria-hidden="true"/>
        </button>
        <Modal title="项目导航" open={searchOpen} footer={null} width={520} centered
            getContainer={() => nav.current?.closest<HTMLElement>('.nt-management') ?? document.body}
            onCancel={() => setSearchOpen(false)} afterOpenChange={open => {if (open) input.current?.focus();}}>
            <Input ref={input} prefix={<Search size={16} aria-hidden="true"/>} placeholder="按名称或用途查找，例如 Webhook"
                aria-label="查找项目功能" value={query} allowClear onChange={e => setQuery(e.target.value)}
                onKeyDown={event => {
                    if (event.nativeEvent.isComposing) return;
                    const first = results.current?.querySelector('a');
                    if (event.key === 'ArrowDown') {event.preventDefault(); first?.focus();}
                    if (event.key === 'Enter' && term && first) {event.preventDefault(); first.click();}
                }}/>
            <div className="pr-project-results" ref={results}>
                {groups.map(group => {
                    const items = matches.filter(entry => entry.group === group);
                    return items.length > 0 && <section key={group}><h3>{group}</h3>
                        <div>{items.map(entry => link(entry))}</div></section>;
                })}
                {!matches.length && <p role="status">没有找到匹配的功能</p>}
            </div>
        </Modal>
    </nav>;
}
