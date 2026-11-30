import {useId, useImperativeHandle, useMemo, useState, type Ref} from 'react';
import {Button, Input} from 'antd';
import {ArrowLeft, BookOpen, ChevronRight, X} from 'lucide-react';
import {Link, useLocation} from 'react-router-dom';
import {manual} from './manual';
import {useBackendRuntime} from '@/hook/BackendRuntimeContext';
import type {ManualTopic} from './manual-question-context';
import {answerFromManual, indexManual, manualSuggestions, findManualSection, isConnectTopic} from './manual-answer';
import './assistant-manual.css';

const index = indexManual(manual);
export type ManualLookup = {show: (query: string) => void; close: () => void};

type IndexedSection = (typeof index)[number];

function GuideLink({section, onNavigate}: {section: IndexedSection; onNavigate?: () => void}) {
    const {capabilities, account} = useBackendRuntime();
    if (section.group === '项目与发布' && account.actions?.includes('project.manage')
        && capabilities.features['projects.manage']?.state === 'available'
        && capabilities.features['ai.chat']?.state === 'available') {
        return <Link to="/ai?assist=project-release" onClick={onNavigate}>让小P协助发布</Link>;
    }
    if (isConnectTopic(section) && capabilities.features['assets.hosts']?.state === 'available') {
        return <Link to="/x-asset?guide=connect" onClick={onNavigate}>带我操作</Link>;
    }
    return null;
}

function Passage({excerpt, section}: {excerpt: string; section: IndexedSection}) {
    return <>
        <p className="xiaop-manual-answer">{excerpt}</p>
        {section.steps.length > 0 && <details key={excerpt} className="xiaop-manual-details">
            <summary aria-label={`展开「${section.title}」的操作步骤`}><ChevronRight aria-hidden size={15}/>操作步骤</summary>
            <ol>{section.steps.map((step, i) => <li key={i}>{step}</li>)}</ol>
        </details>}
    </>;
}

function SectionLinks({section, onNavigate}: {section: IndexedSection; onNavigate?: () => void}) {
    return <div className="xiaop-manual-links">
        <Link to={section.href} onClick={onNavigate}><BookOpen aria-hidden size={15}/>手册原文 · {section.title}</Link>
        <GuideLink section={section} onNavigate={onNavigate}/>
    </div>;
}

export function ManualSectionQuestions({topic, onBack, onNavigate}: {
    topic: ManualTopic; onBack: () => void; onNavigate: () => void;
}) {
    const section = findManualSection(index, topic);
    const [draft, setDraft] = useState('');
    const [asked, setAsked] = useState('');
    const inputId = useId();
    const [answer] = useMemo(() => section && asked ? answerFromManual([section], asked) : [], [section, asked]);
    return <section className="nt-manual-section-questions" aria-label="关于本节的问题与回答">
        <Button type="text" size="small" className="xiaop-manual-back" icon={<ArrowLeft aria-hidden size={15}/>} onClick={onBack}>返回对话</Button>
        {section ? <>
            <h3>{section.title}</h3>
            <form onSubmit={event => {
                event.preventDefault();
                if (draft.trim()) setAsked(draft.trim());
            }}>
                <label htmlFor={inputId}>关于本节的问题</label>
                <Input id={inputId} autoFocus value={draft} maxLength={300}
                    placeholder="输入想了解的按钮、字段或步骤" onChange={event => setDraft(event.target.value)}/>
                <Button type="primary" htmlType="submit" disabled={!draft.trim()}>查询本节</Button>
            </form>
            <div aria-label="本节手册回答" role="region" aria-live="polite">
                {asked && <><h4>{asked}</h4>
                    {answer ? <Passage excerpt={answer.excerpt} section={section}/> :
                        <p>本节未找到对应说明。可以打开原文，或换用页面上的字段名称再问。</p>}
                </>}
                <SectionLinks section={section} onNavigate={onNavigate}/>
            </div>
        </> : <p>当前版本手册中找不到这一节。</p>}
    </section>;
}

export default function AssistantManual({question, ref, onNavigate, hideTrigger, onOpenChange}: {
    question: string; ref: Ref<ManualLookup>; onNavigate?: () => void; hideTrigger?: boolean; onOpenChange?: (open: boolean) => void;
}) {
    const {pathname} = useLocation();
    const [open, setOpen] = useState(false);
    const [asked, setAsked] = useState('');
    const results = useMemo(() => answerFromManual(index, asked), [asked]);
    const [first, ...related] = results;
    const examples = manualSuggestions[pathname] ?? ['为什么找不到主机？', '访问申请的开始时间必须填吗？'];
    function show(query: string) {
        setAsked(query.trim());
        setOpen(true);
        onOpenChange?.(true);
    }
    function close() {
        setOpen(false);
        onOpenChange?.(false);
    }
    useImperativeHandle(ref, () => ({show, close}));
    if (hideTrigger && !open) return null;
    return <div className="nt-assistant-manual">
        {!hideTrigger && <Button icon={<BookOpen size={15} aria-hidden/>} onClick={() => show(question)}>查操作手册</Button>}
        {open && <section aria-label="小P的操作手册回答" className="nt-assistant-manual-result" aria-live="polite">
            <header className="xiaop-manual-heading">
                <h3>{asked || '你想查什么？'}</h3>
                <Button type="text" size="small" aria-label="收起手册回答" title="收起手册回答" icon={<X size={16} aria-hidden/>} onClick={close}/>
            </header>
            {!asked ? <div className="xiaop-manual-suggestions">
                {examples.map(example => <Button key={example} size="small" onClick={() => setAsked(example)}>{example}</Button>)}
            </div> : <>
                {first ? <>
                    <Passage excerpt={first.excerpt} section={first.section}/>
                    <SectionLinks section={first.section} onNavigate={onNavigate}/>
                    {related.length > 0 && <details key={asked} className="xiaop-manual-details xiaop-manual-related">
                        <summary><ChevronRight aria-hidden size={15}/>相关章节</summary>
                        <div>{related.map(({section}) => <Link key={section.href} to={section.href} onClick={onNavigate}>{section.title}</Link>)}</div>
                    </details>}
                </> : <p>没有找到匹配的说明。可以换个页面名称或按钮文字再查一次，也可以<Link to="/help" onClick={onNavigate}>浏览手册目录</Link>。</p>}
            </>}
        </section>}
    </div>;
}
