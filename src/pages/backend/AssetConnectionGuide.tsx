import {useEffect, useImperativeHandle, useRef, useState, type Ref} from 'react';
import {Button, Space, theme} from 'antd';
import {Link, useLocation, useNavigate} from 'react-router-dom';
import {Compass} from 'lucide-react';
import './asset-connection-guide.css';

type Step = 'find' | 'connect' | 'verify';
type Progress = {step: Step; collapsed: boolean};
export type ConnectionGuideHandle = {viewedDetails(): void; openedTerminal(): void};
type Props = {
    ref: Ref<ConnectionGuideHandle>;
    storageKey: string;
    listStatus: 'pending' | 'success' | 'error';
    visible: number;
    total: number;
    filtered: boolean;
    resetFilters(): void;
    refresh(): void;
};

function restore(key: string): Progress | null {
    try {
        const saved = JSON.parse(sessionStorage.getItem(key) ?? 'null');
        if (saved && ['find', 'connect', 'verify'].includes(saved.step) && typeof saved.collapsed === 'boolean') {
            return {step: saved.step, collapsed: saved.collapsed};
        }
    } catch { /* Progress remains usable when browser storage is unavailable. */ }
    return null;
}

export default function AssetConnectionGuide({ref, storageKey, listStatus, visible, total, filtered, resetFilters, refresh}: Props) {
    const [progress, setProgress] = useState<Progress | null>(() => restore(storageKey));
    const location = useLocation();
    const navigate = useNavigate();
    const {token} = theme.useToken();
    const heading = useRef<HTMLElement>(null);
    const entry = useRef<HTMLButtonElement>(null);
    const focusGuide = () => requestAnimationFrame(() => heading.current?.focus({preventScroll: true}));
    const start = () => {
        setProgress(current => ({step: current?.step ?? 'find', collapsed: false}));
        focusGuide();
    };
    const setStep = (step: Step) => {
        setProgress({step, collapsed: false});
        focusGuide();
    };
    const hide = (next: Progress | null) => {
        setProgress(next);
        requestAnimationFrame(() => entry.current?.focus({preventScroll: true}));
    };

    useEffect(() => {
        const params = new URLSearchParams(location.search);
        if (params.get('guide') !== 'connect') return;
        setProgress(current => ({step: current?.step ?? 'find', collapsed: false}));
        focusGuide();
        params.delete('guide');
        navigate({pathname: location.pathname, search: params.toString(), hash: location.hash},
            {replace: true, state: location.state, preventScrollReset: true});
    }, [location, navigate]);

    useEffect(() => {
        try {
            if (progress) sessionStorage.setItem(storageKey, JSON.stringify(progress));
            else sessionStorage.removeItem(storageKey);
        } catch { /* The in-memory guide still works. */ }
    }, [storageKey, progress]);

    useImperativeHandle(ref, () => ({
        viewedDetails: () => setProgress(p => p?.step === 'find' ? {...p, step: 'connect'} : p),
        openedTerminal: () => setProgress(p => p ? {...p, step: 'verify'} : p),
    }), []);

    if (!progress || progress.collapsed) return <div className="nt-connect-guide-entry">
        <Button ref={entry} type="link" size="small" icon={<Compass size={15}/>} onClick={start}>
            {progress ? '继续小P连接引导' : '小P带我连接'}
        </Button>
        {progress && <Button type="text" size="small" onClick={() => hide(null)}>退出引导</Button>}
    </div>;

    const {step} = progress;
    const steps = {find: '1/3 · 查找主机', connect: '2/3 · 打开终端', verify: '3/3 · 核对连接状态'};
    const ready = listStatus === 'success' && visible > 0;
    const retry = <Button size="small" onClick={refresh}>重新读取列表</Button>;
    const access = <Link to="/x-access-request">去「我的申请」查看可申请资源</Link>;
    let instruction;
    let actions;
    if (step === 'verify') {
        instruction = '在新打开的终端标签页完成页面要求的验证，等待会话状态显示「已连接」。如果没有打开标签页，或连接失败，可以返回上一步重新核对主机。';
        actions = <Button size="small" onClick={() => setStep('connect')}>返回核对主机</Button>;
    } else if (listStatus === 'error') {
        instruction = '资产列表读取失败。先重新读取列表，成功后再继续查找。';
        actions = retry;
    } else if (listStatus === 'pending') {
        instruction = '正在读取当前账号可见的资产…';
    } else if (!visible) {
        if (total > 0) {
            instruction = '当前页没有记录，请回到第一页查看资产。';
            actions = <Button size="small" onClick={resetFilters}>显示全部资产</Button>;
        } else if (filtered) {
            instruction = '当前筛选没有匹配的资产。清除分组、标签和搜索条件，再检查列表。';
            actions = <Button size="small" onClick={resetFilters}>清除筛选</Button>;
        } else {
            instruction = '当前账号的资产列表为空。如果需要临时访问，请在「我的申请」查看可申请的资源及审批范围。';
            actions = <>{access}{retry}</>;
        }
    } else if (step === 'find') {
        instruction = '在下方列表查找主机，或用上方搜索框输入名称、别名或主机并按回车。点主机名称可核对协议、地址和端口。';
        actions = <><Button size="small" onClick={() => setStep('connect')}>我已找到主机</Button>
            {filtered ? <Button size="small" onClick={resetFilters}>清除筛选</Button> : access}</>;
    } else {
        instruction = '核对目标主机所在行，点击该行「终端」打开连接。窄屏可横向滚动列表查看其他列。';
        actions = <Button size="small" onClick={() => setStep('find')}>返回查找</Button>;
    }
    return <section ref={heading} tabIndex={-1} aria-label="小P连接引导" className="nt-connect-guide" data-step={ready ? step : undefined}
        style={{background: token.colorFillAlter, borderColor: token.colorBorderSecondary}}>
        <div className="nt-connect-guide-header">
            <strong><Compass size={16} aria-hidden="true"/>小P连接引导</strong>
            <Space size={2}>
                <Button size="small" type="text" onClick={() => hide({...progress, collapsed: true})}>收起引导</Button>
                <Button size="small" type="text" onClick={() => hide(null)}>{step === 'verify' ? '结束引导' : '退出引导'}</Button>
            </Space>
        </div>
        <div aria-live="polite"><b>{steps[step]}</b><p>{instruction}</p></div>
        {actions && <Space wrap>{actions}</Space>}
    </section>;
}
