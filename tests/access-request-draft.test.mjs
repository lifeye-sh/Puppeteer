import assert from 'node:assert/strict';
import test from 'node:test';
import {isAccessRequestPrompt, prepareAccessRequest} from '../src/pages/backend/access-request-draft.ts';

const build = {id: 'a', scopeId: 's', scopeName: '测试', name: 'build-01', maxMinutes: 240};

test('only prepare an access request for an explicit request to act', () => {
    assert.equal(isAccessRequestPrompt('小P，帮我申请访问 build-01 两小时，用于验证发布'), true);
    assert.equal(isAccessRequestPrompt('帮我申请 build-01 两小时，原因是验证发布'), true);
    for (const question of ['如何申请访问？', '我要申请访问吗？', '帮我申请两小时假期']) {
        assert.equal(isAccessRequestPrompt(question), false);
    }
});

test('prefill the eligible resource, duration and reason without guessing ambiguous fields', () => {
    const request = '帮我申请访问 build-01 两小时，原因是验证发布';
    assert.deepEqual(prepareAccessRequest(request, [build]), {target: 'a:s', durationMinutes: 120, reason: '验证发布'});
    assert.equal(prepareAccessRequest(request, [build, {...build, scopeId: 'another'}]).target, undefined);
    assert.equal(prepareAccessRequest('帮我申请访问 build-010，用于核查 build-01', [build]).target, undefined);
    assert.equal(prepareAccessRequest('帮我申请访问 build-01 半小时', [build]).durationMinutes, undefined);
    assert.equal(prepareAccessRequest('帮我申请访问 build-01 一小时或两小时', [build]).durationMinutes, undefined);
});
