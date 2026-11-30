interface ManualChapter {
    group?: string;
    title: string;
    sections: {title: string; text: string}[];
}

export const manualSuggestions: Record<string, string[]> = {
    '/x-asset': ['为什么找不到主机？', '怎么打开终端？'],
    '/x-access-request': ['访问申请的开始时间必须填吗？', '如何撤销申请？'],
    '/storage': ['如何继续上传？', '如何挂载共享盘？'],
    '/projects': ['怎么新建项目？', '如何新建组件？'],
};

function normalizePrompt(text: string) {
    return text.trim().replace(/[?？。！!]+$/, '').replace(/\s+/g, '');
}

const knownQuestions = new Set(Object.values(manualSuggestions).flat().map(normalizePrompt));

const connectTopic = {chapter: '我的资产与远程会话', title: '查找资产并打开终端'};

export function isConnectTopic(topic: {chapter: string; title: string}) {
    return topic.chapter === connectTopic.chapter && topic.title === connectTopic.title;
}

function asksHowToConnect(text: string) {
    return /^(?:请问)?(?:(?:我)?(?:第一次|首次)(?:使用平台)?[，,]?)?(?:怎么|如何|怎样|带我)?连接(?:已授权的?|我的|一台)?(?:主机|服务器)[呢吗]?$/.test(normalizePrompt(text));
}

export function getLocalManualQuestion(text: string) {
    const explicit = /^\s*(?:请)?(?:查(?:看|询)?(?:操作|使用|帮助)?手册|查帮助文档)\s*[：:,，。]?\s*([\s\S]*)$/u.exec(text);
    if (explicit) return explicit[1].trim();
    return knownQuestions.has(normalizePrompt(text)) || asksHowToConnect(text) ? text.trim() : null;
}

// Normalize the colloquial wording of questions only. Answers always quote the shipped manual.
function keywords(question: string) {
    const query = question.normalize('NFKC').toLowerCase()
        .replace(/看不见|找不到|看不到|搜不到/g, '查不到')
        .replace(/服务器|机器/g, '主机')
        .replace(/查不到(?:我的)?主机/g, '查不到资产')
        .replace(/双重验证|双因素认证|两步验证/g, '验证器')
        .replace(/请问|如何|怎样|怎么|为什么|能不能|能否|是否|必须|可以|什么|需要|请帮我|帮我|一下|我想|我要|小p/g, ' ');
    const terms = new Set<string>();
    for (const part of query.match(/[a-z0-9_-]+|[\p{Script=Han}]+/gu) ?? []) {
        if (part.length < 2) continue;
        if (/^[a-z0-9_-]/.test(part)) terms.add(part);
        else {
            for (let i = 0; i < part.length - 1; i++) terms.add(part.slice(i, i + 2));
        }
    }
    return [...terms];
}

export function indexManual(chapters: ManualChapter[]) {
    return chapters.flatMap(chapter => chapter.sections.map(section => {
        const lines = section.text.replace(/`{3}[\s\S]*?`{3}/g, '')
            .split(/\r?\n/).map(line => line.trim())
            .filter(line => line && !line.startsWith('![') && !line.startsWith('|'));
        const paragraphs = lines.map(line => line.replace(/^\d+\.\s*|\*\*|`/g, ''));
        return {
            title: section.title, chapter: chapter.title, group: chapter.group,
            href: '/help?' + new URLSearchParams({topic: chapter.title, section: section.title}),
            paragraphs, steps: paragraphs.filter((_, i) => /^\d+\.\s/.test(lines[i])),
            searchable: [section.title, ...paragraphs].join('\n').toLowerCase(),
        };
    }));
}

export function findManualSection(index: ReturnType<typeof indexManual>, topic: {chapter: string; title: string}) {
    return index.find(section => section.chapter === topic.chapter && section.title === topic.title);
}

export function answerFromManual(index: ReturnType<typeof indexManual>, question: string) {
    const connect = asksHowToConnect(question);
    const candidates = connect ? index.filter(isConnectTopic) : index;
    const terms = keywords(connect ? '打开终端' : question.slice(0, 300));
    if (!terms.length) return [];
    // Common pairs such as “时间” carry less evidence than a specific term such as “审批”.
    const weights = terms.map(term => {
        const frequency = index.filter(section => section.searchable.includes(term)).length;
        return {term, weight: 1 + Math.log((index.length + 1) / (1 + frequency))};
    });
    const score = (value: string) => weights.reduce((sum, {term, weight}) =>
        value.includes(term) ? sum + weight : sum, 0);
    const troubleshooting = /失败|错误|不到|不见|没有|无法|未显示|不能|中断/.test(question);
    return candidates.map(section => {
        const title = section.title.toLowerCase();
        const ranked = section.paragraphs.map(paragraph => ({paragraph, score: score(paragraph.toLowerCase())}))
            .sort((a, b) => b.score - a.score);
        const matchCount = terms.filter(term => section.searchable.includes(term)).length;
        // A shared generic word amid an otherwise unrelated question is insufficient evidence.
        const coverage = matchCount / terms.length;
        const best = ranked[0];
        const sentences = best?.paragraph.match(/[^。！？]+[。！？]?/gu) ?? [];
        // Prefer the source sentence that answers the question, e.g. the default start time.
        const [answer] = sentences.map((sentence, pos) => ({pos, score: score(sentence.toLowerCase())}))
            .filter(({pos}) => troubleshooting || !/^(若|如果|未显示)/.test(sentences[pos].trim()))
            .sort((a, b) => b.score - a.score);
        const start = answer?.pos ?? 0;
        const excerpt = sentences.slice(start, start + 2).join('').trim();
        return {section, excerpt, coverage,
            score: (best?.score ?? 0) + score(title) + score(section.searchable) / 4};
    }).filter(hit => hit.coverage >= 0.45 && hit.excerpt && hit.score > 0)
        .sort((a, b) => b.score - a.score).slice(0, 3);
}
