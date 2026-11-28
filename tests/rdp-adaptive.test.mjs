import assert from 'node:assert/strict';
import {test} from 'node:test';
import {watchRDPSize} from '../src/pages/backend/rdp-viewport.ts';
import {canReopenRDP, rdpRetryDelay} from '../src/pages/backend/rdp-recovery.ts';

const small = {width: 800, height: 600};
const medium = {width: 1280, height: 720};
const large = {width: 1920, height: 1080};

test('only a stable visible change after the first frame negotiates another desktop', t => {
    t.mock.timers.enable({apis: ['setTimeout']});
    const requests = [];
    const sizes = watchRDPSize(medium, size => requests.push(size));
    sizes.observe({...medium});
    sizes.firstFrame();
    sizes.firstFrame();
    t.mock.timers.tick(4000);
    assert.deepEqual(requests, []);
    sizes.observe(small);
    t.mock.timers.tick(499);
    sizes.observe(large);
    t.mock.timers.tick(499);
    sizes.observe({...large});
    assert.deepEqual(requests, []);
    t.mock.timers.tick(1);
    assert.deepEqual(requests, [large]);
    assert.ok(sizes.matches(large));
    sizes.observe(small);
    sizes.dispose();
    t.mock.timers.tick(2000);
    assert.deepEqual(requests, [large]);
});

test('resizes during setup settle at first frame and hidden/restored original sizes cancel', t => {
    t.mock.timers.enable({apis: ['setTimeout']});
    const requests = [];
    const sizes = watchRDPSize(medium, size => requests.push(size));
    sizes.observe(small);
    t.mock.timers.tick(2000);
    assert.deepEqual(requests, []);
    sizes.firstFrame();
    sizes.observe(undefined);
    t.mock.timers.tick(2000);
    sizes.observe(small);
    sizes.observe(medium);
    t.mock.timers.tick(2000);
    assert.deepEqual(requests, []);
    const hiddenStart = watchRDPSize(undefined, size => requests.push(size));
    hiddenStart.observe(large);
    hiddenStart.firstFrame();
    t.mock.timers.tick(500);
    assert.deepEqual(requests, [large]);
});

test('only a recorded retryable close permits a fresh RDP reservation', async () => {
    for (const decision of ['retry', 'stop', undefined]) {
        const result = ['wait', 'wait', decision];
        const delays = [];
        assert.equal(await canReopenRDP(async () => result.shift(), new AbortController().signal,
            {wait: async delay => {delays.push(delay)}}), decision === 'retry');
        assert.deepEqual(delays, [250, 750]);
    }
    assert.equal(await canReopenRDP(async () => 'wait', new AbortController().signal, {wait: async () => {}}), false);
    assert.deepEqual(Array.from({length: 6}, (_, used) => rdpRetryDelay(used)), [1000,2000,4000,8000,16000,undefined]);
});

test('manual replacement or unmount cancels a pending retry decision', async () => {
    const controller = new AbortController();
    let lookups = 0;
    const cancelled = await canReopenRDP(async () => {lookups++; return 'wait'}, controller.signal,
        {wait: async () => {controller.abort()}});
    assert.equal(cancelled, false);
    assert.equal(lookups, 1);
    const duringRequest = new AbortController();
    assert.equal(await canReopenRDP(async () => {duringRequest.abort(); return 'retry'}, duringRequest.signal), false);
});

test('an extended offline period consumes no audit polls; restored network checks the original session', async t => {
    t.mock.timers.enable({apis: ['setTimeout']});
    for (const decision of ['retry', 'stop']) {
        const network = Object.assign(new EventTarget(), {navigator: {onLine: false}});
        let reads = 0;
        const result = canReopenRDP(async () => {reads++; return decision}, new AbortController().signal, {network});
        network.dispatchEvent(new Event('online'));
        t.mock.timers.tick(90000);
        assert.equal(reads, 0);
        network.navigator.onLine = true;
        network.dispatchEvent(new Event('online'));
        assert.equal(await result, decision === 'retry');
        assert.equal(reads, 1);
    }
});

test('loss of connectivity on the last poll preserves it; closing a panel cancels the offline wait', async () => {
    for (const abort of [false, true]) {
        const network = Object.assign(new EventTarget(), {navigator: {onLine: true}});
        const controller = new AbortController();
        let reads = 0;
        const {promise: waiting, resolve: onOffline} = Promise.withResolvers();
        const result = canReopenRDP(async () => {
            reads++;
            if (reads === 8) network.navigator.onLine = false;
            return reads <= 8 ? 'wait' : 'retry';
        }, controller.signal, {network, onOffline, wait: async () => {}});
        await waiting;
        if (abort) controller.abort();
        network.navigator.onLine = true;
        network.dispatchEvent(new Event('online'));
        assert.equal(await result, !abort);
        assert.equal(reads, abort ? 8 : 9);
    }
});
