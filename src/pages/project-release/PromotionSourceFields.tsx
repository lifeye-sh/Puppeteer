import {Form, Select} from 'antd';
import type {ProjectConfiguration, ReleasePlan} from '@/api/project-release-api';

export default function PromotionSourceFields({configuration, plans, loading}: {configuration: ProjectConfiguration; plans: ReleasePlan[]; loading: boolean}) {
    const form = Form.useFormInstance();
    const selectedUnitId = Form.useWatch('unitId', form);
    const {units, environments} = configuration;
    const tier = (environmentId: string) => environments.find(env => env.id === environmentId)?.tier;
    const destination = units.find(unit => unit.id === selectedUnitId);
    const sources = plans.filter(plan => {
        const source = units.find(unit => unit.id === plan.unitId);
        if (!source || !destination) return false;
        const sourceTier = tier(source.environmentId);
        return (sourceTier === 'test' || sourceTier === 'staging') && source.componentId === destination.componentId
            && source.mode === destination.mode && source.targetOS === destination.targetOS && source.targetArch === destination.targetArch;
    });
    return <>
        <Form.Item name="unitId" label="生产部署单元" rules={[{required: true, message: '请选择生产部署单元'}]}>
            <Select placeholder="选择生产部署单元" options={units.filter(unit => tier(unit.environmentId) === 'production').map(unit => ({label: unit.name, value: unit.id}))}
                onChange={() => form.resetFields(['sourcePlanId'])}/>
        </Form.Item>
        <Form.Item name="sourcePlanId" label="来源计划" rules={[{required: true, message: '请选择来源计划'}]}>
            <Select disabled={!destination} loading={loading} placeholder="选择同组件、同平台和同运行方式的测试或预发布计划"
                options={sources.map(plan => ({label: plan.name, value: plan.id}))}/>
        </Form.Item>
    </>;
}
