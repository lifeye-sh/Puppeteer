import {useContext, useEffect, useRef} from 'react';
import {Button, Empty, Input, Select, theme} from 'antd';
import {MessageCircle, Search} from 'lucide-react';
import {Link, useSearchParams} from 'react-router-dom';
import type {Components} from 'react-markdown';
import {MarkdownRenderer} from '@/components/MarkdownRenderer';
import {legacyManual, manual} from './manual';
import {AskManualContext} from './manual-question-context';
import './help.css';

const screenshots = import.meta.glob<string>('../../../docs/manual/images/*.{png,webp}', {
    eager: true, import: 'default', query: '?url',
});

const manualComponents: Components = {
    img: ({src, alt}) => {
        const relative = typeof src === 'string' ? src.replace(/^\.\//, '') : '';
        const url = screenshots['../../../docs/manual/' + relative];
        if (!url) return <span>{alt}</span>;
        return <a className="help-screenshot" href={url} target="_blank" rel="noopener noreferrer"
            aria-label={`${alt}，在新标签页查看原图`} title="在新标签页查看原图">
            <img src={url} alt={alt} loading="lazy" decoding="async"/>
        </a>;
    },
};

function destination(topic: string, section?: string) {
    const params = new URLSearchParams({topic});
    if (section) params.set('section', section);
    return '?' + params.toString();
}

function excerpt(text: string, term: string) {
    const plain = text.replace(/[*#`|]/g, '').replace(/\s+/g, ' ').trim();
    const start = Math.max(0, plain.toLowerCase().indexOf(term) - 32);
    return (start ? '…' : '') + plain.slice(start, start + 110) + (start + 110 < plain.length ? '…' : '');
}

export default function HelpPage({legacy = false}: {legacy?: boolean}) {
    const chapters = legacy ? legacyManual : manual;
    const askAbout = useContext(AskManualContext);
    const groups = [...new Set(chapters.map(item => item.group))];
    const [params, setParams] = useSearchParams();
    const chapter = chapters.find(item => item.title === params.get('topic')) ?? chapters[0];
    const section = params.get('section');
    const query = params.get('q') ?? '';
    const term = query.trim().toLowerCase();
    const article = useRef<HTMLElement>(null);
    const {token} = theme.useToken();

    useEffect(() => {
        if (term || !article.current) return;
        const target = Array.from(article.current.querySelectorAll('h3')).find(node => node.textContent === section);
        if (target) target.scrollIntoView({block: 'start'});
        else if (article.current.getBoundingClientRect().top < 0) article.current.scrollIntoView();
    }, [chapter, section, term]);

    const hits = term ? chapters.flatMap(item => {
        const candidates = [{title: '', text: item.intro}, ...item.sections].map(part => ({
            title: part.title,
            text: part.text.replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1'),
        }));
        return candidates.filter(part => {
            const label = part.title || item.group + ' ' + item.title;
            return (label + ' ' + part.text).toLowerCase().includes(term);
        }).map(part => ({chapter: item.title, ...part}));
    }) : [];

    return <main lang="zh-CN" className="help-manual" style={{color: token.colorText, background: token.colorBgContainer, borderColor: token.colorBorderSecondary}}>
        <header className="help-heading">
            <div>
                <h1>{legacy ? '旧版系统操作手册' : '系统操作手册'}</h1>
                <p className="help-image-hint">界面截图使用示例数据，点击可查看原图。</p>
            </div>
            <Input aria-label="搜索帮助文档" placeholder="搜索菜单、操作或错误提示" prefix={<Search size={16}/>}
                allowClear value={query} onChange={event => {
                    const next = new URLSearchParams(params);
                    if (event.target.value) next.set('q', event.target.value);
                    else next.delete('q');
                    setParams(next, {replace: true, preventScrollReset: true});
                }}/>
        </header>
        <div className="help-layout">
            <nav className="help-contents" aria-label="手册目录">
                {groups.map(group => <div key={group}>
                    <div className="help-group">{group}</div>
                    {chapters.filter(item => item.group === group).map(item => <Link key={item.title}
                        aria-current={!term && chapter === item ? 'page' : undefined}
                        to={destination(item.title)}>{item.title}</Link>)}
                </div>)}
            </nav>
            <div className="help-mobile-contents"><Select aria-label="选择手册章节" value={chapter.title}
                onSelect={title => setParams({topic: title})}
                options={groups.map(group => ({label: group, options: chapters.filter(item => item.group === group)
                    .map(item => ({label: item.title, value: item.title}))}))}/></div>
            {term ? <section className="help-results" aria-label="搜索结果">
                <h2 aria-live="polite">搜索结果（{hits.length}）</h2>
                {hits.length ? hits.map(hit => <div key={hit.chapter + '/' + hit.title} className="help-hit">
                    <Link to={destination(hit.chapter, hit.title)}>{hit.title || hit.chapter}</Link>
                    {hit.title && <small>{hit.chapter}</small>}
                    <p>{excerpt(hit.text, term)}</p>
                </div>) : <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="没有匹配的内容，请换一个菜单名或关键词。"/>}
            </section> : <article ref={article} className="help-article">
                <h2>{chapter.title}</h2>
                {chapter.intro && <MarkdownRenderer text={chapter.intro} components={manualComponents}/>}
                {chapter.sections.length > 1 && <nav className="help-in-page" aria-label="本章操作">
                    {chapter.sections.map(part => <Link key={part.title}
                        to={destination(chapter.title, part.title)}>{part.title}</Link>)}
                </nav>}
                {chapter.sections.map(part => <section key={part.title}>
                    <h3>{part.title}</h3>
                    <MarkdownRenderer text={part.text} components={manualComponents}/>
                    {!legacy && askAbout && <Button size="small" icon={<MessageCircle size={14}/>}
                        aria-label={'问小P：' + part.title}
                        onClick={() => askAbout({chapter: chapter.title, title: part.title})}>问小P</Button>}
                </section>)}
            </article>}
        </div>
    </main>;
}
