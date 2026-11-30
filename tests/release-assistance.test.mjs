import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {matchReleaseChoice, matchReleaseUnit, namedReleasePlan, releaseIntent, releaseNextStep, releasePlatformNotes, releaseStartPath} from '../src/pages/backend/release-assistance.ts';
import {releaseGuide} from '../src/pages/backend/release-guide.ts';

const testEnv = {id: 'test-id', name: '集成测试', slug: 'uat', tier: 'test'};
const prod = {id: 'prod-id', name: '正式', slug: 'live', tier: 'production'};
const environments = [testEnv, prod];
const unit = {id: 'linux-test', slug: 'api-lx', name: '接口测试单元', componentId: 'comp', environmentId: testEnv.id,
    targetOS: 'linux', targetArch: 'amd64', mode: 'systemd', runtimeConfigured: true, artifactId: 'artifact'};
const win = {...unit, id: 'win-prod', slug: 'api-win', name: '订单生产单元', environmentId: prod.id, targetOS: 'windows', mode: 'windows-service'};
const config = {project: {id: 'p', accessRole: 'owner', archived: false}, components: [{id: 'comp'}], environments, units: [unit, win]};

test('requests for explanation open guidance; requests to act open a reviewable preparation', () => {
    for (const text of ['跨平台发布项目怎么做？', '指导我部署 Windows 服务', '帮我查看项目发布记录', '发布到 Linux 为什么失败？', '项目怎么回滚？', 'K8s 部署失败了怎么办？']) {
        assert.equal(releaseIntent(text), 'guide', text);
    }
    for (const text of ['帮我发布订单服务到 Windows', '我想把项目部署到 Linux', '小P，请帮我准备跨平台发布', '帮我发布', '帮我发布 Mercury', '帮我部署 Mercury', '帮我把 Mercury 发到 Linux']) {
        assert.equal(releaseIntent(text), 'prepare', text);
    }
    for (const text of ['如何配置凭据', '帮我发布一篇文章', '帮我申请访问发布服务器', '不要发布这个项目', '帮我发到微信']) {
        assert.equal(releaseIntent(text), null, text);
    }
});

test('prefill only a unique named project or version and keep punctuation in slugs literal', () => {
    const a = {id: '1', name: '订单项目', slug: 'orders-api'};
    const b = {id: '2', name: '订单项目二期', slug: 'orders-api-v2'};
    assert.equal(matchReleaseChoice('发布 orders-api-v2', [a,b]), b);
    assert.equal(matchReleaseChoice('发布订单项目二期', [a,b]), undefined);
    assert.equal(matchReleaseChoice('发布 orders-api-staging', [a,b]), undefined);
    assert.equal(matchReleaseChoice('发布 v1.2.3', [{id:'v',name:'v1.2.3'}])?.id, 'v');
    assert.equal(matchReleaseChoice('发布 v1x2x3', [{id:'v',name:'v1.2.3'}]), undefined);
});

test('only prefill a single valid, explicit plan identifier', () => {
    assert.equal(namedReleasePlan('帮我发布，计划标识为 api-test-1.0'), 'api-test-1.0');
    assert.equal(namedReleasePlan('计划标识：“release-v2”，部署到 Linux'), 'release-v2');
    for (const input of ['帮我发布 v1.0', '计划标识为 foo/bar', '计划标识为 first 或 second',
        '计划标识为 first，计划标识为 second', '计划标识为 '+'a'.repeat(65)]) {
        assert.equal(namedReleasePlan(input), '', input);
    }
});

test('unit matching intersects explicit unit, environment, OS and architecture without guessing', () => {
    const units = [unit, win];
    assert.equal(matchReleaseUnit('发布到 Windows x64 生产环境', units, environments), win);
    assert.equal(matchReleaseUnit('发布到集成测试', units, environments), unit);
    assert.equal(matchReleaseUnit('发布到 uat', units, environments), unit);
    assert.equal(matchReleaseUnit('发布到 Linux 和 Windows', units, environments), undefined);
    assert.equal(matchReleaseUnit('发布到 windows', [unit], environments), undefined);
    assert.equal(matchReleaseUnit('发布到测试环境 windows', units, environments), undefined);
    assert.equal(matchReleaseUnit('发布到 Linux 灰度环境', units, environments), undefined);
    assert.equal(matchReleaseUnit('发布到 macOS amd64', units, environments), undefined);
    assert.equal(matchReleaseUnit('部署 api-win 到 Linux', units, environments), undefined);
    assert.equal(matchReleaseUnit('帮我跨平台发布', [unit], environments), undefined);
    assert.equal(matchReleaseUnit('部署到 Linux', [unit, {...unit,id:'other'}], environments), undefined);
    const appComponents = [{id:'comp',name:'订单接口',slug:'order-api'},{id:'admin',name:'管理控制台',slug:'admin-ui'}];
    assert.equal(matchReleaseUnit('将管理控制台组件部署到 Windows', units, environments, appComponents), undefined);
    assert.equal(matchReleaseUnit('将订单接口组件部署到 Windows', units, environments, appComponents), win);
    assert.equal(matchReleaseUnit('将未登记的组件部署到 Windows', units, environments, appComponents), undefined);
    for (const unsupported of ['Windows 容器', 'IIS', 'Compose', 'K8s']) {
        assert.equal(matchReleaseUnit('帮我部署到 '+unsupported, units, environments), undefined);
    }
    const container = {...win, id:'container', mode:'windows-container'};
    assert.equal(matchReleaseUnit('帮我发布到 Windows 容器', [...units,container], environments), container);
    assert.equal(matchReleaseUnit('发布到 systemd', units, environments), unit);
    const site = {...win, id:'site', mode:'iis-static'};
    assert.equal(matchReleaseUnit('发布到 IIS', [...units,site], environments), site);
    assert.equal(matchReleaseUnit('发布到 IIS 反向代理', [...units,site], environments), undefined);
});

test('route to the first missing configuration item or the native wizard', () => {
    const next = (data, id) => releaseNextStep(data, 'me', id);
    assert.equal(next({...config, components: [], environments: [], units: []}).view, 'components');
    assert.equal(next({...config, environments: [], units: []}).view, 'environments');
    assert.equal(next({...config, units: []}).view, 'units');
    const checkUnit = u => next({...config, units: [u]}, u.id);
    assert.deepEqual(checkUnit({...unit, artifactId: ''}).params, {unitId: unit.id});
    assert.equal(checkUnit({...unit, artifactId: ''}).view, 'unit-artifact');
    assert.equal(checkUnit({...unit, runtimeConfigured: false}).view, 'runtime');
    assert.deepEqual(checkUnit({...unit, mode: 'files', runtimeConfigured: false}).params, {start:'1'});
    assert.deepEqual(next(config, win.id).params, {start:'1'});
    assert.match(releasePlatformNotes(win), /windows \/ amd64.*Windows|windows \/ amd64.*原生服务/);
});

test('archived, viewer and restricted environments only link to existing plans', () => {
    const project = config.project;
    const restricted = {...config, project: {...project, accessRole:'maintainer'},
        environments: [testEnv,{...prod,policy:{configure:['other']}}]};
    for (const c of [{...config, project:{...project,archived:true}}, {...config, project:{...project,accessRole:'viewer'}}, restricted]) {
        const next = releaseNextStep(c, 'me', win.id);
        assert.equal(next.view, 'releases');
        assert.deepEqual(next.params, {});
    }
    assert.deepEqual(releaseNextStep(restricted, 'me', unit.id).params, {start:'1'});
});

test('handoff preselects a unit and version but never creates a plan or starts execution', () => {
    const route = new URL(releaseStartPath('project/id', win, 'v&2'), 'https://local.invalid');
    assert.equal(route.pathname, '/projects/project%2Fid');
    assert.deepEqual(Object.fromEntries(route.searchParams), {view:'releases',start:'1',component:'comp',environment:prod.id,unit:win.id,version:'v&2'});
    assert.equal(releaseStartPath('p'), '/projects/p?view=releases&start=1');
});

test('guide reads the requested workflow and exact deep link from the shipped release manual', () => {
    const chapters = ['projects','project-targets'].flatMap(file => {
        const raw = readFileSync(new URL('../docs/manual/'+file+'.md', import.meta.url), 'utf8');
        return raw.split(/^## /m).slice(1).map(body => {
            const [intro, ...sections] = body.split(/^### /m);
            return {group:'项目与发布', title:intro.split('\n')[0].trim(), sections:sections.map(section => {
                const [heading,...lines] = section.split('\n');
                return {title:heading.trim(),text:lines.join('\n')};
            })};
        });
    });
    const cases = [
        ['Windows 服务怎么发布？', '发布 Windows 服务或 IIS 站点', '服务包装器'],
        ['K8s 发布失败怎么办', '更新既有 Kubernetes Deployment 的容器镜像', '先点「观察」'],
        ['怎么回滚？', '失败、回滚和日常运维', '历史健康运行'],
        ['Linux systemd 怎么部署', '准备目标机和运行配置', '可执行权限'],
        ['制品怎么上传？', '准备可追溯的制品', '上传'],
        ['发布审批怎么提交', '把测试版本发布到指定主机', '在「发布审批」提交请求'],
        ['怎么做跨平台发布', '用小P准备跨平台发布', 'Linux 和 Windows'],
    ];
    for (const [prompt, title, excerpt] of cases) {
        assert.equal(releaseIntent(prompt), 'guide', prompt);
        const result = releaseGuide(prompt, chapters);
        assert.equal(result.title, title);
        assert.ok(result.steps.some(step => step.includes(excerpt)), prompt);
        const link = new URL(result.href, 'https://local.invalid');
        assert.equal(link.searchParams.get('section'), title);
        assert.ok(chapters.some(chapter => chapter.title === link.searchParams.get('topic') && chapter.sections.some(section => section.title === title)));
    }
});
