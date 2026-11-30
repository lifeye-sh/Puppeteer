import {lazy, Suspense, useEffect, useImperativeHandle, useRef, useState, type Ref} from 'react';
import {Maximize2, Minimize2, X} from 'lucide-react';
import {Spin} from 'antd';
import {useLocation} from 'react-router-dom';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import type {ManualQuestionHandle, ManualTopic} from '../help/manual-question-context';
import XiaopMascot from './XiaopMascot';
import './backend-ai-floating.css';

const ManualQuestions = lazy(() => import('../help/AssistantManual').then(module => ({default: module.ManualSectionQuestions})));
const Chat = lazy(() => import('./BackendAIPage'));

export default function BackendAIFloating({ref}: {ref?: Ref<ManualQuestionHandle>}) {
    const {account, capabilities} = useBackendRuntime();
    const {pathname} = useLocation();
    if (capabilities.features['ai.chat']?.state !== 'available') return null;
    return <FloatingChat key={account.id} ref={ref} hidden={pathname === '/ai'}/>;
}

function FloatingChat({hidden, ref}: {hidden: boolean; ref?: Ref<ManualQuestionHandle>}) {
    const [topic, setTopic] = useState<ManualTopic | null>(null);
    const [open, setOpen] = useState(false);
    const [mounted, setMounted] = useState(false);
    const [expanded, setExpanded] = useState(false);
    const [toolbarHost, setToolbarHost] = useState<HTMLDivElement | null>(null);
    const origin = useRef<HTMLElement | null>(null);
    const launcher = useRef<HTMLButtonElement>(null);
    const panel = useRef<HTMLElement>(null);

    useImperativeHandle(ref, () => ({askAbout(nextTopic) {
        origin.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
        setTopic(nextTopic);
        setOpen(true);
    }}), []);

    const close = () => {
        const target = origin.current;
        setOpen(false);
        origin.current = null;
        // On a phone the launcher becomes visible after the panel has closed.
        requestAnimationFrame(() => (target?.isConnected ? target : launcher.current)?.focus({preventScroll: true}));
    };
    const followLink = () => {
        setOpen(false);
        setTopic(null);
        origin.current = null;
    };
    const backToChat = () => {
        setTopic(null);
        setMounted(true);
    };

    useEffect(() => {
        if (open && !hidden && !topic) panel.current?.focus({preventScroll: true});
    }, [open, hidden, topic]);

    useEffect(() => {
        const viewport = window.visualViewport;
        const element = panel.current;
        if (!open || hidden || !viewport || !element) return;
        // Mobile keyboards can shrink the visual viewport without resizing the layout viewport.
        const fitViewport = () => {
            element.style.setProperty('--ai-visible-height', viewport.height + 'px');
            element.style.setProperty('--ai-occluded-bottom', Math.max(0, window.innerHeight - viewport.height - viewport.offsetTop) + 'px');
        };
        fitViewport();
        viewport.addEventListener('resize', fitViewport);
        viewport.addEventListener('scroll', fitViewport);
        return () => {
            viewport.removeEventListener('resize', fitViewport);
            viewport.removeEventListener('scroll', fitViewport);
            element.style.removeProperty('--ai-visible-height');
            element.style.removeProperty('--ai-occluded-bottom');
        };
    }, [open, hidden]);

    return <div className="nt-ai-floating" hidden={hidden}>
        <section ref={panel} id="nt-ai-floating-dialog" role="dialog" aria-modal="false"
            aria-labelledby="nt-ai-floating-title" tabIndex={-1} hidden={!open}
            className={'nt-ai-floating-panel' + (expanded ? ' is-expanded' : '')}
            onKeyDown={event => {
                if (event.key === 'Escape' && !event.defaultPrevented && panel.current?.contains(event.target as Node)) {
                    event.stopPropagation();
                    close();
                }
            }}>
            <header className="nt-ai-floating-header">
                <XiaopMascot className="nt-ai-floating-avatar"/>
                <h2 id="nt-ai-floating-title" className="nt-ai-floating-title">小P <span>AI 助手</span></h2>
                <div ref={setToolbarHost} className="nt-ai-floating-toolbar" hidden={!!topic}/>
                <button type="button" className="nt-ai-floating-resize" aria-pressed={expanded}
                    aria-label={expanded ? '缩小对话窗口' : '放大对话窗口'} title={expanded ? '缩小对话窗口' : '放大对话窗口'}
                    onClick={() => setExpanded(value => !value)}>
                    {expanded ? <Minimize2 size={17}/> : <Maximize2 size={17}/>}
                </button>
                <button type="button" aria-label="收起小P对话" title="收起，保留当前对话" onClick={close}><X size={20}/></button>
            </header>
            <div className="nt-ai-floating-content">
                {topic && <Suspense fallback={<div className="nt-ai-floating-loading"><Spin/></div>}>
                    <ManualQuestions key={JSON.stringify(topic)} topic={topic} onBack={backToChat} onNavigate={followLink}/>
                </Suspense>}
                {mounted && <div className="nt-ai-floating-chat" hidden={!!topic}>
                    <Suspense fallback={<div className="nt-ai-floating-loading"><Spin/> 正在打开对话…</div>}>
                        <Chat embedded toolbarHost={toolbarHost} onManualNavigate={followLink}/>
                    </Suspense>
                </div>}
            </div>
        </section>
        <button ref={launcher} type="button" className={'nt-ai-mascot' + (open ? ' is-open' : '')}
            aria-label={open ? '收起小P' : '打开小P AI 助手'} title={open ? '收起小P' : '打开小P AI 助手'}
            aria-expanded={open} aria-controls="nt-ai-floating-dialog" aria-haspopup="dialog"
            onClick={() => {
                if (open) close();
                else {setMounted(true); setOpen(true);}
            }}>
            <XiaopMascot/><span>小P</span>
        </button>
    </div>;
}
