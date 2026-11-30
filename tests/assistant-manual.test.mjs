import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {answerFromManual, findManualSection, getLocalManualQuestion, indexManual} from '../src/pages/help/manual-answer.ts';

function readManualSection(file, chapter, section) {
    const markdown = readFileSync(new URL('../docs/manual/' + file + '.md', import.meta.url), 'utf8');
    const heading = '### ' + section;
    const body = markdown.slice(markdown.indexOf(heading) + heading.length).split(/^##+ /m)[0];
    assert.ok(markdown.includes('## ' + chapter) && markdown.includes(heading));
    return {title: chapter, sections: [{title: section, text: body}]};
}

const sections = indexManual([
    readManualSection('workspace', '我的资产与远程会话', '查找资产并打开终端'),
    readManualSection('workspace', '我的 Web 资产与存储空间', '上传、恢复传输和挂载共享盘'),
    readManualSection('administration', '访问控制', '临时访问申请与审批'),
]);

test('manual answers quote the relevant instructions and link to their exact section', () => {
    for (const [question, fragment] of [
        ['为什么找不到主机？', '清除搜索并刷新'],
        ['访问申请的开始时间必须填吗？', '留空表示批准后立即生效'],
        ['如何挂载共享盘？', '设为 RDP 默认存储'],
    ]) {
        const [hit] = answerFromManual(sections, question);
        assert.ok(hit.excerpt.includes(fragment));
        assert.ok(hit.section.paragraphs.some(p => p.includes(hit.excerpt)));
        const url = new URL(hit.section.href, 'https://example.test');
        assert.equal(url.pathname, '/help');
        assert.equal(url.searchParams.get('topic'), hit.section.chapter);
        assert.equal(url.searchParams.get('section'), hit.section.title);
        assert.ok(hit.section.steps.length > 0);
    }
    assert.deepEqual(answerFromManual(sections, '天气预报'), []);
});

test('only explicit lookups or complete known questions take the local send path', () => {
    assert.equal(getLocalManualQuestion(' 查手册：开始时间怎么填？'), '开始时间怎么填？');
    assert.equal(getLocalManualQuestion('为什么找不到主机'), '为什么找不到主机');
    assert.equal(getLocalManualQuestion('查手册'), '');
    assert.equal(getLocalManualQuestion('第一次连接主机'), '第一次连接主机');
    assert.equal(answerFromManual(sections, '第一次连接主机')[0]?.section.title, '查找资产并打开终端');
    for (const text of ['帮我申请 build-01 两小时', '帮我删除文件', '如何撤销申请？同时帮我处理这条申请']) {
        assert.equal(getLocalManualQuestion(text), null);
    }
});

test('section follow-ups resolve the shipped chapter and answer only from that section', () => {
    const topic = {chapter: '访问控制', title: '临时访问申请与审批'};
    const section = findManualSection(sections, topic);
    assert.ok(section);
    const [answer] = answerFromManual([section], '开始时间必须填吗？');
    assert.match(answer.excerpt, /留空表示批准后立即生效/);
    assert.equal(answer.section.href, section.href);
    assert.deepEqual(answerFromManual([section], '如何挂载共享盘？'), []);
    assert.equal(findManualSection(sections, {...topic, chapter: '旧版操作手册'}), undefined);
    assert.equal(findManualSection(sections, {...topic, title: '不存在的小节'}), undefined);
});
