import assert from 'node:assert/strict';
import {test} from 'node:test';
import {describeInstallerObservation} from '../src/pages/project-release/installer-observation.ts';

const uninstall = {action: 'uninstall', expectedVersion: '2.0', previousVersion: '2.0', detectedVersion: '2.0'};

test('pending and cancelled uninstall show the version observed at handoff', () => {
    for (const [state, status] of [['manual_required', '等待人工卸载'], ['manual_cancelled', '已取消人工卸载交接']]) {
        assert.deepEqual(describeInstallerObservation({...uninstall, state}), {
            status, target: '移除 2.0', detection: '交接时 2.0',
        });
    }
});

test('a manual uninstall requires a confirmed absent registration and a null detected version', () => {
    const verified = {...uninstall, state: 'manual_verified', detectedVersion: null};
    assert.deepEqual(describeInstallerObservation({...verified, absenceConfirmed: true}), {
        status: '已确认卸载', target: '移除 2.0', detection: '无安装登记',
    });
    for (const incomplete of [verified, {...verified, absenceConfirmed: false},
        {...verified, absenceConfirmed: true, detectedVersion: '2.0'},
        {...verified, absenceConfirmed: true, detectedVersion: undefined}]) {
        assert.equal(describeInstallerObservation(incomplete).status, '卸载结果待核实');
    }
});

test('previous install and upgrade observations keep their version detection semantics', () => {
    for (const action of ['install', 'upgrade']) {
        assert.deepEqual(describeInstallerObservation({action, state: 'manual_verified', expectedVersion: '2.0', detectedVersion: '2.0.0'}), {
            status: '已检测到目标安装版本', target: '2.0', detection: '2.0.0',
        });
    }
    const pending = describeInstallerObservation({action: 'uninstall', state: 'manual_required'});
    assert.equal(pending.target, '未记录待卸载版本');
    assert.equal(pending.detection, '未报告检测版本');
});
