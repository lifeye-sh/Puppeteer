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
    t.mock.timers.tick(600);
    sizes.observe(large);
    t.mock.timers.tick(700);
    sizes.observe({...large});
    t.mock.timers.tick(300);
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
    t.mock.timers.tick(1000);
    assert.deepEqual(requests, [large]);
});

test('only a recorded retryable close permits a fresh RDP reservation', async () => {
    for (const decision of ['retry', 'stop', undefined]) {
        const result = ['wait', 'wait', decision];
        const delays = [];
        assert.equal(await canReopenRDP(async () => result.shift(), new AbortController().signal,
            async delay => {delays.push(delay)}), decision === 'retry');
        assert.deepEqual(delays, [250, 750]);
    }
    assert.equal(await canReopenRDP(async () => 'wait', new AbortController().signal, async () => {}), false);
    assert.deepEqual(Array.from({length: 6}, (_, used) => rdpRetryDelay(used)), [1000,2000,4000,8000,16000,undefined]);
});

test('manual replacement or unmount cancels a pending retry decision', async () => {
    const controller = new AbortController();
    let lookups = 0;
    const cancelled = await canReopenRDP(async () => {lookups++; return 'wait'}, controller.signal,
        async () => {controller.abort()});
    assert.equal(cancelled, false);
    assert.equal(lookups, 1);
    const duringRequest = new AbortController();
    assert.equal(await canReopenRDP(async () => {duringRequest.abort(); return 'retry'}, duringRequest.signal), false);
});
