import requests, {baseUrl} from './core/requests';

export interface Project {
    id: string;
    ownerId: string;
    accessRole: 'owner' | 'maintainer' | 'viewer';
    slug: string;
    name: string;
    description: string;
    archived: boolean;
    version: number;
    createdAt: string;
    updatedAt: string;
}
export type ProjectInput = Pick<Project, 'slug' | 'name' | 'description'> & {version?: number};
export type ConfigurationKind = 'components' | 'environments' | 'units';
export type ComponentInput = ProjectInput & {kind: string; runtime: string};
export type EnvironmentInput = ProjectInput & {tier: string};
export type UnitInput = ProjectInput & {componentId: string; environmentId: string; targetOS: string; targetArch: string; mode: string};
type ConfigurationRecord = {id: string; projectId: string; version: number; updatedAt: string};
export type ProjectComponent = ComponentInput & ConfigurationRecord;
export type ProjectEnvironment = EnvironmentInput & ConfigurationRecord & {policy?: EnvironmentPolicy};
export interface EnvironmentPolicy {configure: string[]; deploy: string[]; approve: string[]; operate: string[]; prepare?: string[]; requireApproval: boolean}
export interface EnvironmentAccess {version: number; policy: EnvironmentPolicy | null; canEdit: boolean; configure: boolean; deploy: boolean; approve: boolean; operate: boolean; prepare: boolean; requireApproval: boolean}
export interface HostSource {projectId:string;unitId:string;kind:'windows-feature'|'windows-runtime-msi'|'debian-runtime'|'debian-library';package:string;version?:string;sha256?:string;productCode?:string}
export interface HostPreparation {id:string;planId:string;assetId:string;scope:HostSource;digest:string;state:string;version:number;mine:boolean;expiresAt:string}
export interface PlanReview {id: string; planId: string; snapshotSha256: string; projectVersion: number; requesterId: string; reviewerId: string; reason: string; state: 'pending' | 'approved' | 'rejected' | 'cancelled'; decisionNote: string; version: number; createdAt: string; expiresAt: string; decidedAt: string | null; expired: boolean; contextChanged: boolean; canDecide: boolean; canCancel: boolean}
export interface PlanReviews {items: PlanReview[]; canRequest: boolean; requireApproval: boolean; maxCount: number}
export interface FileRun {canInspectIis?: boolean; canInspectCompose?: boolean; currentArtifactSha256?: string; retention?: string; id: string; planId: string; reviewId: string; snapshotSha256: string; state: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown'; reason: string; createdAt: string; queueUntil: string; startedAt: string | null; deadline: string | null; endedAt: string | null; asset: TargetAsset | null; redacted: boolean; canStart: boolean; canCancel: boolean; canReconcile: boolean; canPrepareRollback: boolean; revision: number | null; manifestSha256?: string; confirmedAt?: string}
export interface FileRollbackPreview {runId: string; unitId: string; unitVersion: number; currentRevision: number; sourceRevision: number; artifactVersion: string; artifactSha256: string}
export interface FileRuns {items: FileRun[]; total: number; pageSize: number; canCreate: boolean; maxCount: number}
export interface ProjectSourceInput {name: string; componentId: string; kind: 'github' | 'jenkins'; workflowFile?: string; workflowTag?: string; endpoint: string; repository: string; job: string; username: string; secretId: string; secretVersion: number}
export interface ProjectSource extends ProjectSourceInput {id: string; enabled: boolean; version: number; createdAt: string}
export interface ProjectSources {items: ProjectSource[]; canEdit: boolean; canImport: boolean; maxCount: number; jenkinsEndpoints: string[]}
export interface SourceSelection {buildId?: string; workflowSha?: string; repository: string; runId: number; artifactId: number; commitSha: string; job: string; artifactPath: string; sha256: string}
export interface SourceImportInput {idempotencyKey: string; sourceVersion: number; version: string; targetOS: string; targetArch: string; selection: SourceSelection}
export interface SourceImport {id: string; artifactId: string | null; selection: SourceSelection; sha256: string; createdAt: string}
export interface SourceImports {items: SourceImport[]; total: number; pageSize: number}
export interface FileRunInput {idempotencyKey: string; snapshotSha256: string; assetId: string; reviewId: string; rollout?: {id: string; version: number}}
export type WindowsServiceAction = 'start'|'stop'|'restart';
export interface WindowsServiceOperation {canReconcile?:boolean; id:string; action:WindowsServiceAction; issuedAt:string; deadline:string; state:'running'|'unknown'|'succeeded'|'failed'; reason?:string}
export interface WindowsRuntimeObservation {state:'absent'|'definition_changed'|'stopped'|'running'; health:'healthy'|'unhealthy'|'not_running'|'unverified'; integrity:'verified'|'unverified'; processId:number; checkedAt:string}
export interface WindowsRun {canManageOperations:boolean;canPrepareRollback:boolean; canReadRuntime:boolean; preparedExecutable?:string; steps?: {name:string; state:string}[]; retention?: 'complete' | 'pending'; revision?:number; currentSha256?:string; updatedAt:string; id: string; asset: TargetAsset | null; state: 'running' | 'unknown' | 'succeeded' | 'failed' | 'cancelled'; reason: string; startedAt: string; deadline: string; executionPrepared: boolean; canCancel: boolean; canReconcile: boolean}
export interface RuntimeTemplate {id: string; name: string; revision: number; runtime: string; targetOS: string; mode: string; hosting?: 'native' | 'wrapper' | 'environment' | 'aspnet-framework'; requiresInterpreter: boolean; requiresEntry: boolean; requirements: string[]}
export interface WindowsPlanCompatibility {scope: 'windows-plan-compatibility-v1'; snapshotSha256: string; compatible: boolean; canDeploy: false; checkedAt: string; checks: {code: string; passed: boolean; message: string}[]}
export interface RuntimeTemplateInput {upstreamPort?: number; serviceName?: string; account?: string; scmWorkingDirectory?: string; arguments?: string[]; id: string; revision: number; unitVersion: number; directory: string; entry: string; interpreter: string; user: string; group?: string; runtimeConsumerUnit?: string; runtimeConsumerName?: string; port: number}
export interface RuntimeTemplatePreview {template: RuntimeTemplate; unitVersion: number; config: RuntimeConfig; sha256: string}
export interface TemplateVersionRef {revision: number; sha256: string}
export interface TemplateVersion extends TemplateVersionRef {preview: RuntimeTemplatePreview; createdAt: string}
export type DeploymentUnit = UnitInput & ConfigurationRecord & {runtimeConfigured: boolean; artifactId: string};
export interface ProjectConfiguration {project: Project; components: ProjectComponent[]; environments: ProjectEnvironment[]; units: DeploymentUnit[]}
export type CatalogOption = {value: string; label: string};
export interface ConfigurationCatalog {
    kinds: CatalogOption[]; runtimes: CatalogOption[]; tiers: CatalogOption[];
    systems: CatalogOption[]; architectures: CatalogOption[];
    modes: (CatalogOption & {systems: string[]; kinds: string[]; runtimes: string[]})[];
    executionAvailable: boolean;
}
const options = {errorMode: 'local' as const};
export interface ServiceRun {
    preparedExecutable?: string;
	retention?: 'pending' | 'complete' | 'deferred';
	canReadLogs: boolean;
	canReadRuntime: boolean;
    canManageService: boolean;
    id: string; planId: string; reviewId: string; snapshotSha256: string;
    state: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown';
    reason: string; createdAt: string; queueUntil: string; startedAt: string | null; deadline: string | null; endedAt: string | null;
    asset: TargetAsset | null; redacted: boolean; canStart: boolean; canCancel: boolean; canReconcile: boolean; canPrepareRollback: boolean; revision: number | null;
    manifestSha256?: string; currentArtifactSha256?: string; definitionSha256?: string;
    steps: {name: string; state: string; startedAt: string; finishedAt: string}[] | null;
}
export interface TargetAsset {id: string; name: string; host: string; protocol: string}
export interface UnitTarget {id: string; asset?: TargetAsset; ready: boolean; checks: {code: string; status: 'passed' | 'blocked' | 'unknown'; message: string}[]}
export interface UnitTargets {items: UnitTarget[]; unitVersion: number; archived: boolean; canEdit: boolean; checkedAt: string; ready: boolean; scope: string}
export const projectRoleLabels = {owner: '所有者', maintainer: '维护者', viewer: '查看者'};
export interface ServiceLogs {text: string; truncated: boolean; observedAt: string; activeState: string; scope: 'current-service-invocation'}
export interface SSHPreflight {evidence: {observedAt: string; architecture: string; directory: "present" | "missing" | "unavailable"; writable: boolean; freeBytes: number; systemd: boolean; dockerCLI: boolean}; requiredBytes: number; architectureMatches: boolean; diskSufficient: boolean}
export interface ServicePreflight {ready: boolean; checks: {code: string; passed: boolean}[]; checkedAt: string; scope: 'systemd-target-prerequisites-v1'}
export interface ServiceOperation {id: string; sourceRunId: string; action: 'start' | 'stop' | 'restart'; state: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown'; reason: string; createdAt: string; endedAt: string | null; canStart: boolean; canCancel: boolean; canResolve: boolean; canReconcile: boolean}
export interface ServiceRuntime {observedAt: string; activeState: 'active' | 'inactive' | 'failed'; startupEnabled: boolean; startupMatches: boolean; mainPid: number; restarts: number; health: 'healthy' | 'unhealthy' | 'not_running' | 'not_configured'; scope: 'current-service-runtime-v1'}
export interface ProjectMember {userId: string; username: string; role: 'maintainer' | 'viewer'; enabled: boolean}
export interface ProjectMembers {items: ProjectMember[]; version: number; archived: boolean}
export type GeneratedSecretPurpose = 'internal' | 'webhook';
export interface ProjectSecret {id: string; name: string; version: number; versions: number[]; purpose?: GeneratedSecretPurpose | 'external' | 'legacy'}
export interface ProjectSecrets {items: ProjectSecret[]; canEdit: boolean; supportsGeneration?: boolean}
export interface GeneratedProjectSecret {secret: ProjectSecret; replayed: boolean; value?: string}
export interface ProjectSecretReference {kind: 'environment' | 'source' | 'webhook' | 'plan'; label: string; version: number}
export interface PlanServiceGrantInput {name: string; unitId: string; sourcePlanId: string; clientId: string}
export interface PlanServiceGrant extends PlanServiceGrantInput {id: string; enabled: boolean; version: number; createdAt: string}
export interface PlanScheduleInput {name: string; unitId: string; sourcePlanId: string; scheduledAt: string; idempotencyKey: string}
export type PlanScheduleState = 'pending' | 'created' | 'failed' | 'missed' | 'canceled';
export interface PlanSchedule {
    id: string; name: string; unitId: string; sourcePlanId: string; scheduledAt: string; expiresAt: string;
    state: PlanScheduleState; reason: string; planId: string; version: number; createdAt: string; finishedAt?: string;
}
export interface PlanWebhookInput {name: string; unitId: string; sourcePlanId: string; secretId: string; secretVersion: number}
export interface PlanWebhook extends PlanWebhookInput {id: string; enabled: boolean; createdAt: string; version: number}
export interface EnvironmentVariable {name: string; value?: string; secretId?: string; secretVersion?: number}
export interface EnvironmentVariables {items: EnvironmentVariable[]; version: number; canEdit: boolean}
export interface ProcessConfig {executable: string; arguments: string[]; workingDirectory: string; startTimeoutSeconds: number; stopTimeoutSeconds: number; runTimeoutSeconds: number}
export interface HealthConfig {kind: 'none' | 'tcp' | 'http'; port: number; path: string; tls: boolean; expectedStatus: number; timeoutSeconds: number; intervalSeconds: number; attempts: number}
export interface IISBinding {protocol: 'http' | 'https'; ipAddress: string; port: number; hostname: string; certificateThumbprint: string; sni: boolean}
export interface DeploymentConfig {
    directory: string; retainVersions: number;
    systemd?: {environmentOnly?: boolean; name: string; user: string; group: string; restart: 'no' | 'on-failure' | 'always'; enabled: boolean; persistentData?: boolean};
    windowsService?: {hosting?: 'native' | 'wrapper'; runtimeConsumerUnit?: string; runtimeConsumerName?: string; maxProcesses?: number; name: string; displayName: string; startMode: 'automatic' | 'manual' | 'delayed-auto'; account: 'LocalService' | 'NetworkService' | 'LocalSystem'};
    iis?: {upstreamPort?: number; siteName: string; applicationPool: string; managedRuntimeVersion: 'none' | 'v4.0'; pipelineMode: 'Integrated' | 'Classic'; bindings: IISBinding[]};
    compose?: {services: ComposeService[]};
}
export interface ComposeService {
    name: string; image: string; command: string[]; uid: number; gid: number;
    memoryMiB: number; cpuPercent: number; pids: number;
    restart: 'no' | 'on-failure' | 'always' | 'unless-stopped';
    ports: {hostIP: string; published: number; target: number; protocol: 'tcp' | 'udp'}[];
}
export interface TaskResultContract {successExitCodes: number[]; requiredFiles?: string[]}
export interface LocalTaskDefinition {
    format: 'nt-local-task-v1';
    planId: string;
    snapshotSha256: string;
    targetOS: 'linux' | 'windows';
    targetArch: string;
    process: Pick<ProcessConfig, 'executable' | 'arguments' | 'workingDirectory' | 'runTimeoutSeconds' | 'stopTimeoutSeconds'>;
    taskResult: TaskResultContract;
}
export interface PlatformTaskSchedule {owner: 'platform'; cron: string; timezone: string; misfire: 'skip' | 'fire_once'; overlap: 'skip'}
export type TaskSchedule = PlatformTaskSchedule | {owner: 'system'};
export interface RuntimeConfig {taskResult?: TaskResultContract; taskSchedule?: TaskSchedule; process: ProcessConfig | null; health: HealthConfig; deployment?: DeploymentConfig; reviewedTemplate?: TemplateVersionRef}
export interface UnitRuntime {unit: DeploymentUnit; config: RuntimeConfig | null; canEdit: boolean; processAllowed: boolean; healthAllowed: boolean; taskScheduleNext?: string[]}
export interface ArtifactInput {componentId: string; version: string; targetOS: string; targetArch: string; sha256: string}
export interface PlatformFinding {path: string; format: string; architecture: string; os: string; status: string; note: string}
export interface PlatformReport {version: number; status: string; scannedFiles: number; binaryFiles: number; reviewFiles: number; conflictFiles: number; firstConflict?: string; findings: PlatformFinding[]; truncated: boolean}
export interface ProjectArtifact extends ArtifactInput {id: string; filename: string; size: number; expandedSize: number; entryCount: number; createdAt: string; contentAvailable: boolean; referenceCount: number; platformReport: PlatformReport | null}
export interface UnitArtifact {unit: DeploymentUnit; artifact: ProjectArtifact | null; canEdit: boolean}
export interface ProjectArtifacts {items: ProjectArtifact[]; canEdit: boolean; usedBytes: number; maxBytes: number; maxFileBytes: number; maxCount: number; keepCount?: number; canSetRetention?: boolean; projectVersion: number}
export interface ReleaseVersionInput {name: string; description: string; items: {artifactId: string; sha256: string}[]}
export interface ReleaseVersion {id: string; name: string; description: string; manifestSha256: string; itemCount: number; referenceCount: number; createdAt: string}
export interface ReleaseVersions {items: ReleaseVersion[]; canEdit: boolean; maxCount: number; maxItems: number}
export interface ReleaseVersionDetail extends ReleaseVersion {manifest: {version: number; items: {componentId: string; targetOS: string; targetArch: string; artifactId: string; sha256: string}[]}; artifacts: ProjectArtifact[]; canEdit: boolean}
export const projectReleaseApi = {
    iisProxyPackageUrl: (project: string, unit: string) => `${baseUrl()}/projects/${project}/units/${unit}/runtime/iis-proxy-package`,
    serviceRuns: (id: string, plan: string, page: number) => requests.get<{items: ServiceRun[]; total: number; pageSize: number; canCreate: boolean; maxCount: number}>('/projects/'+id+'/plans/'+plan+'/service-runs?page='+page, options),
    serviceRun: (id: string, run: string) => requests.get<ServiceRun & {events: {sequence: number; fromState: string; toState: string; reason: string; createdAt: string}[]}>('/projects/'+id+'/service-runs/'+run, options),
    serviceLogs: (id: string, run: string) => requests.get<ServiceLogs>('/projects/'+id+'/service-runs/'+run+'/logs', options),
    serviceOperations: (id: string, run: string, page: number) => requests.get<{items: ServiceOperation[]; total: number; pageSize: number}>('/projects/'+id+'/service-runs/'+run+'/operations?page='+page, options),
    createServiceOperation: (id: string, run: string, input: {action: ServiceOperation['action']; idempotencyKey: string}) => requests.post<{id: string}>('/projects/'+id+'/service-runs/'+run+'/operations', input, options),
    serviceOperationAction: (id: string, operation: string, action: 'start' | 'cancel' | 'reconcile' | 'resolve-interrupted') => requests.post('/projects/'+id+'/service-operations/'+operation+'/'+action, {}, options),
    serviceRuntime: (id: string, run: string) => requests.get<ServiceRuntime>('/projects/'+id+'/service-runs/'+run+'/runtime', options),
    servicePreflight: (id: string, run: string) => requests.post<ServicePreflight>('/projects/'+id+'/service-runs/'+run+'/preflight', {}, options),
    createServiceRun: (id: string, plan: string, input: FileRunInput) => requests.post<{id: string}>('/projects/'+id+'/plans/'+plan+'/service-runs', input, options),
    startServiceRun: (id: string, run: string) => requests.post('/projects/'+id+'/service-runs/'+run+'/start', {}, options),
    cancelServiceRun: (id: string, run: string) => requests.post('/projects/'+id+'/service-runs/'+run+'/cancel', {}, options),
    reconcileServiceRun: (id: string, run: string) => requests.post('/projects/'+id+'/service-runs/'+run+'/reconcile', {}, options),
    windowsRollbackPreview: (id: string, run: string) => requests.get<FileRollbackPreview>('/projects/'+id+'/windows-runs/'+run+'/rollback-plan', options),
    prepareWindowsRollback: (id: string, run: string, input: {idempotencyKey:string; unitVersion:number; currentRevision:number}) => requests.post<ReleasePlanDetail>('/projects/'+id+'/windows-runs/'+run+'/rollback-plan', input, options),
    serviceRollbackPreview: (id: string, run: string) => requests.get<FileRollbackPreview>('/projects/'+id+'/service-runs/'+run+'/rollback-plan', options),
    prepareServiceRollback: (id: string, run: string, input: {idempotencyKey: string; unitVersion: number}) => requests.post<ReleasePlanDetail>('/projects/'+id+'/service-runs/'+run+'/rollback-plan', input, options),
    fileRollbackPreview: (project: string, run: string) => requests.get<FileRollbackPreview>('/projects/'+project+'/file-runs/'+run+'/rollback-plan', options),
    prepareFileRollback: (project: string, run: string, input: {unitVersion: number; idempotencyKey: string}) => requests.post<ReleasePlanDetail>('/projects/'+project+'/file-runs/'+run+'/rollback-plan', input, options),
    builds: (project: string, source: string, page: number) => requests.get<{items: ProjectBuild[]; total: number; pageSize: number; canManage: boolean}>('/projects/'+project+'/sources/'+source+'/builds?page='+page, options),
    startBuild: (project: string, source: string, input: {sourceVersion: number; idempotencyKey: string; commitSha?: string}) => requests.post<ProjectBuild>('/projects/'+project+'/sources/'+source+'/builds', input, options),
    refreshBuild: (project: string, run: string) => requests.post<ProjectBuild>('/projects/'+project+'/build-runs/'+run+'/refresh', {}, options),
    cancelBuild: (project: string, run: ProjectBuild) => requests.post<ProjectBuild>('/projects/'+project+'/build-runs/'+run.id+'/cancel', {version: run.version}, options),
    buildLog: (project: string, run: string) => requests.post<{text: string; truncated: boolean}>('/projects/'+project+'/build-runs/'+run+'/log', {}, options),
    sources: (id: string) => requests.get<ProjectSources>('/projects/'+id+'/sources', options),
    createSource: (id: string, input: ProjectSourceInput) => requests.post<ProjectSource>('/projects/'+id+'/sources', input, options),
    enableSource: (id: string, source: ProjectSource, enabled: boolean) => requests.put<ProjectSource>('/projects/'+id+'/sources/'+source.id, {version: source.version, enabled}, options),
    importSource: (id: string, source: string, input: SourceImportInput) => requests.post<ProjectArtifact>('/projects/'+id+'/sources/'+source+'/imports', input, options),
    sourceImports: (id: string, source: string, page: number) => requests.get<SourceImports>('/projects/'+id+'/sources/'+source+'/imports?page='+page, options),

    fileOperations: (project:string,run:string)=>requests.get<{items:WindowsServiceOperation[]; canOperate:boolean}>(`/projects/${project}/file-runs/${run}/operations`,options),
    startFileOperation: (project:string,run:string,input:{action:WindowsServiceAction;idempotencyKey:string})=>requests.post<{id:string}>(`/projects/${project}/file-runs/${run}/operations`,input,options),
    resolveFileOperation:(project:string,id:string)=>requests.post(`/projects/${project}/file-operations/${id}/reconcile`,{},options),
    fileRuntime: (id: string, run: string, mode:'iis'|'compose') => requests.get<{observedAt:string; state:'healthy'|'removed'|'previous_healthy'|'stopped'|'unhealthy'; revision:number}>('/projects/'+id+'/file-runs/'+run+'/'+mode+'-runtime', options),
    fileRuns: (id: string, plan: string, page: number) => requests.get<FileRuns>('/projects/'+id+'/plans/'+plan+'/file-runs?page='+page, options),
    fileRun: (id: string, run: string) => requests.get<FileRun & {events: {sequence: number; fromState: string; toState: string; reason: string; createdAt: string}[]}>('/projects/'+id+'/file-runs/'+run, options),
    createFileRun: (id: string, plan: string, input: FileRunInput) => requests.post<{id: string}>('/projects/'+id+'/plans/'+plan+'/file-runs', input, options),
    startFileRun: (id: string, run: string) => requests.post('/projects/'+id+'/file-runs/'+run+'/start', {}, options),
    cancelFileRun: (id: string, run: string) => requests.post('/projects/'+id+'/file-runs/'+run+'/cancel', {}, options),
    reconcileFileRun: (id: string, run: string) => requests.post('/projects/'+id+'/file-runs/'+run+'/reconcile', {}, options),
    confirmFileActivation: (id: string, run: string) => requests.post('/projects/'+id+'/file-runs/'+run+'/confirm-applied', {}, options),
    runtimeTemplates: (id: string, unit: string) => requests.get<{items: RuntimeTemplate[]; unitVersion: number; canEdit: boolean}>('/projects/'+id+'/units/'+unit+'/runtime-templates', options),
    previewRuntimeTemplate: (id: string, unit: string, input: RuntimeTemplateInput) => requests.post<RuntimeTemplatePreview>('/projects/'+id+'/units/'+unit+'/runtime-templates/preview', input, options),
    templateVersions: (id: string, unit: string) => requests.get<TemplateVersion[]>('/projects/'+id+'/units/'+unit+'/runtime-templates/versions', options),
    pinTemplateVersion: (id: string, unit: string, input: RuntimeTemplateInput, reviewedSha256: string) => requests.post<TemplateVersion>('/projects/'+id+'/units/'+unit+'/runtime-templates/versions', {input, reviewedSha256}, options),
    planReviews: (id: string, plan: string) => requests.get<PlanReviews>('/projects/'+id+'/plans/'+plan+'/reviews', options),
    requestPlanReview: (id: string, plan: string, input: {idempotencyKey: string; snapshotSha256: string; reason: string}) => requests.post<PlanReview>('/projects/'+id+'/plans/'+plan+'/reviews', input, options),
    decidePlanReview: (id: string, review: PlanReview, decision: string, note: string) => requests.put<PlanReview>('/projects/'+id+'/plans/'+review.planId+'/reviews/'+review.id, {version: review.version, snapshotSha256: review.snapshotSha256, decision, note}, options),
    environmentAccess: (id: string, environment: string) => requests.get<EnvironmentAccess>('/projects/'+id+'/environments/'+environment+'/access-policy', options),
    hostPreparations: (id:string,plan:string,asset:string) => requests.get<{items:HostPreparation[];sources:HostSource[];online:boolean}>(`/projects/${id}/plans/${plan}/targets/${asset}/host-preparations`,options),
    createHostPreparation: (id:string,plan:string,asset:string,scope:HostSource,idempotencyKey:string) => requests.post<HostPreparation>(`/projects/${id}/plans/${plan}/targets/${asset}/host-preparations`,{scope,idempotencyKey},options),
    hostPreparationAction: (id:string,run:HostPreparation,op:'approve'|'reject'|'cancel'|'apply'|'check') => requests.post<HostPreparation>(`/projects/${id}/host-preparations/${run.id}/${op}`,{digest:run.digest,version:run.version},options),
    saveEnvironmentAccess: (id: string, environment: string, version: number, policy: EnvironmentPolicy | null) => requests.put<EnvironmentAccess>('/projects/'+id+'/environments/'+environment+'/access-policy', {version, policy}, options),
    probeRuns: (id: string, planId: string, page: number) => requests.get<ProbeRuns>(`/projects/${id}/plans/${planId}/probe-runs?page=${page}`, options),
    probeRun: (id: string, runId: string) => requests.get<ProbeRunDetail>(`/projects/${id}/probe-runs/${runId}`, options),
    createProbeRun: (id: string, planId: string, input: {idempotencyKey: string; snapshotSha256: string; assetId: string}) => requests.post<{id: string}>(`/projects/${id}/plans/${planId}/probe-runs`, input, options),
    startProbeRun: (id: string, runId: string) => requests.post(`/projects/${id}/probe-runs/${runId}/start`, {}, options),
    cancelProbeRun: (id: string, runId: string) => requests.post(`/projects/${id}/probe-runs/${runId}/cancel`, {}, options),
    reconcileProbeRun: (id: string, runId: string, input: {snapshotSha256: string; note: string; confirmReadOnly: boolean; password: string; totp: string}) => requests.post(`/projects/${id}/probe-runs/${runId}/reconcile`, input, options),
    sshPreflight: (id: string, planId: string, snapshotSha256: string, assetId: string) => requests.post<SSHPreflight>(`/projects/${id}/plans/${planId}/preflight/ssh`, {snapshotSha256, assetId}, options),
    preflightReports: (id: string, planId: string) => requests.get<PreflightReports>(`/projects/${id}/plans/${planId}/preflight`, options),
    runPreflight: (id: string, planId: string, snapshotSha256: string) => requests.post<PreflightReport>(`/projects/${id}/plans/${planId}/preflight`, {snapshotSha256}, options),
    plans: (id: string) => requests.get<{items: ReleasePlan[]; canEdit: boolean; maxCount: number}>(`/projects/${id}/plans`, options),
    plan: (id: string, planId: string) => requests.get<ReleasePlanDetail>(`/projects/${id}/plans/${planId}`, options),
    localTaskDefinition: (id: string, planId: string) => requests.get<LocalTaskDefinition>(`/projects/${id}/plans/${planId}/local-task-definition`, options),
    windowsPlanCompatibility: (id: string, planId: string, assetId: string, snapshotSha256: string) => requests.post<WindowsPlanCompatibility>(`/projects/${id}/plans/${planId}/windows-compatibility`, {assetId, snapshotSha256}, options),
    windowsRuns: (id: string, planId: string, page: number, runId?: string) => {
        const query = new URLSearchParams({page: String(page)});
        if (runId) query.set('runId', runId);
        return requests.get<{items: WindowsRun[]; total: number}>(`/projects/${id}/plans/${planId}/windows-runs?${query}`, options);
    },
    startWindowsRun: (id: string, planId: string, input: FileRunInput) => requests.post<{id: string}>(`/projects/${id}/plans/${planId}/windows-runs`, input, options),
    windowsOperations: (project:string,run:string)=>requests.get<{items:WindowsServiceOperation[]}>(`/projects/${project}/windows-runs/${run}/operations`,options),
    startWindowsOperation: (project:string,run:string,input:{action:WindowsServiceAction;idempotencyKey:string})=>requests.post<{id:string}>(`/projects/${project}/windows-runs/${run}/operations`,input,options),
    resolveWindowsOperation:(project:string,id:string)=>requests.post(`/projects/${project}/windows-operations/${id}/reconcile`,{},options),
    windowsLogs: (id:string,run:string)=>requests.get<{text:string;truncated:boolean;processId:number;observedAt:string}>(`/projects/${id}/windows-runs/${run}/logs`,options),
    windowsRuntime: (id: string, runId: string) => requests.get<WindowsRuntimeObservation>(`/projects/${id}/windows-runs/${runId}/runtime`,options),
    windowsRunAction: (id: string, runId: string, action: 'cancel' | 'reconcile') => requests.post(`/projects/${id}/windows-runs/${runId}/${action}`, {}, options),
    createPlan: (id: string, input: ReleasePlanInput) => requests.post<ReleasePlanDetail>(`/projects/${id}/plans`, input, options),
    deletePlan: (id: string, planId: string) => requests.delete(`/projects/${id}/plans/${planId}`, options),
    versions: (id: string) => requests.get<ReleaseVersions>(`/projects/${id}/versions`, options),
    version: (id: string, versionId: string) => requests.get<ReleaseVersionDetail>(`/projects/${id}/versions/${versionId}`, options),
    createVersion: (id: string, input: ReleaseVersionInput) => requests.post<ReleaseVersionDetail>(`/projects/${id}/versions`, input, options),
    deleteVersion: (id: string, versionId: string) => requests.delete(`/projects/${id}/versions/${versionId}`, options),
    unitArtifact: (id: string, unit: string) => requests.get<UnitArtifact>(`/projects/${id}/units/${unit}/artifact`, options),
    selectArtifact: (id: string, unit: string, artifact: ProjectArtifact, version: number) => requests.put(`/projects/${id}/units/${unit}/artifact`, {artifactId: artifact.id, sha256: artifact.sha256, version}, options),
    clearArtifact: (id: string, unit: string, version: number) => requests.delete(`/projects/${id}/units/${unit}/artifact?version=${version}`, options),
    artifacts: (id: string) => requests.get<ProjectArtifacts>(`/projects/${id}/artifacts`, options),
    setArtifactRetention: (id: string, version: number, keepCount: number) => requests.put(`/projects/${id}/artifact-retention`, {version, keepCount}, options),
    inspectArtifact: (id: string, artifactId: string) => requests.post<ProjectArtifact>(`/projects/${id}/artifacts/${artifactId}/inspect`, {}, options),
    uploadArtifact: (id: string, input: ArtifactInput, file: File) => {
        const body = new FormData(); body.append('metadata', JSON.stringify(input)); body.append('file', file);
        return requests.postForm<ProjectArtifact>(`/projects/${id}/artifacts`, body, options);
    },
    deleteArtifact: (id: string, artifactId: string) => requests.delete(`/projects/${id}/artifacts/${artifactId}`, options),
    downloadArtifact: async (id: string, artifact: ProjectArtifact) => {
        const response = await fetch(`${baseUrl()}/projects/${id}/artifacts/${artifact.id}/download`, {cache: 'no-store'});
        if (!response.ok) {
            const error = await response.json().catch(() => ({})) as {message?: string};
            throw new Error(error.message || `下载失败（${response.status}）`);
        }
        if (!response.headers.get('Content-Type')?.includes('application/zip')) throw new Error('下载响应格式错误，请重新登录后重试');
        const blob = await response.blob();
        const url = URL.createObjectURL(blob);
        const anchor = document.createElement('a'); anchor.href = url; anchor.download = artifact.filename;
        document.body.appendChild(anchor); anchor.click(); anchor.remove();
        setTimeout(() => URL.revokeObjectURL(url), 60000);
    },
    runtime: (id: string, unit: string) => requests.get<UnitRuntime>(`/projects/${id}/units/${unit}/runtime`, options),
    saveRuntime: (id: string, unit: string, config: RuntimeConfig, version: number, clearTaskResult?: boolean, clearTaskSchedule?: boolean) => requests.put(`/projects/${id}/units/${unit}/runtime`, {config, version, clearTaskResult, clearTaskSchedule}, options),
    previewTaskSchedule: (id: string, unit: string, schedule: PlatformTaskSchedule) => requests.post<string[]>(`/projects/${id}/units/${unit}/runtime/task-schedule-preview`, schedule, options),
    clearRuntime: (id: string, unit: string, version: number) => requests.delete(`/projects/${id}/units/${unit}/runtime?version=${version}`, options),
    planServiceGrants: (id: string) => requests.get<{items: PlanServiceGrant[]; canManage: boolean}>(`/projects/${id}/plan-service-grants`, options),
    createPlanServiceGrant: (id: string, input: PlanServiceGrantInput) => requests.post<PlanServiceGrant>(`/projects/${id}/plan-service-grants`, input, options),
    revokePlanServiceGrant: (id: string, grant: PlanServiceGrant) => requests.post<PlanServiceGrant>(`/projects/${id}/plan-service-grants/${grant.id}/revoke`, {version: grant.version}, options),
    planSchedules: (id: string) => requests.get<{items: PlanSchedule[]; canManage: boolean}>(`/projects/${id}/plan-schedules`, options),
    createPlanSchedule: (id: string, input: PlanScheduleInput) => requests.post<PlanSchedule>(`/projects/${id}/plan-schedules`, input, options),
    cancelPlanSchedule: (id: string, schedule: PlanSchedule) => requests.post<PlanSchedule>(`/projects/${id}/plan-schedules/${schedule.id}/cancel`, {version: schedule.version}, options),
    planWebhooks: (id: string) => requests.get<{items: PlanWebhook[]; canManage: boolean}>(`/projects/${id}/plan-webhooks`, options),
    createPlanWebhook: (id: string, input: PlanWebhookInput) => requests.post<PlanWebhook>(`/projects/${id}/plan-webhooks`, input, options),
    disablePlanWebhook: (id: string, hook: PlanWebhook) => requests.post<PlanWebhook>(`/projects/${id}/plan-webhooks/${hook.id}/disable`, {version: hook.version}, options),
    secrets: (id: string) => requests.get<ProjectSecrets>(`/projects/${id}/secrets`, options),
    secretReferences: (id: string, secretId: string) =>
        requests.get<{items: ProjectSecretReference[]}>(`/projects/${id}/secrets/${secretId}/references`, options),
    generateSecret: (id: string, name: string, purpose: GeneratedSecretPurpose, idempotencyKey: string) =>
        requests.post<GeneratedProjectSecret>(`/projects/${id}/secrets/generate`, {name, purpose, idempotencyKey}, options),
    generateSecretVersion: (id: string, secret: ProjectSecret, purpose: GeneratedSecretPurpose, idempotencyKey: string) =>
        requests.post<GeneratedProjectSecret>(`/projects/${id}/secrets/${secret.id}/generate`, {version: secret.version, purpose, idempotencyKey}, options),
    importExternalCredential: (id: string, name: string, value: string) =>
        requests.post<ProjectSecret>(`/projects/${id}/secrets`, {name, value, purpose: 'external'}, options),
    createSecret: (id: string, name: string, value: string) => requests.post(`/projects/${id}/secrets`, {name, value}, options),
    rotateSecret: (id: string, secret: ProjectSecret, value: string) => requests.put(`/projects/${id}/secrets/${secret.id}`, {value, version: secret.version}, options),
    deleteSecret: (id: string, secret: ProjectSecret) => requests.delete(`/projects/${id}/secrets/${secret.id}?version=${secret.version}`, options),
    variables: (id: string, environment: string) => requests.get<EnvironmentVariables>(`/projects/${id}/environments/${environment}/variables`, options),
    saveVariables: (id: string, environment: string, items: EnvironmentVariable[], version: number) => requests.put(`/projects/${id}/environments/${environment}/variables`, {items, version}, options),
    members: (id: string) => requests.get<ProjectMembers>(`/projects/${id}/members`, options),
    addMember: (id: string, username: string, role: string, version: number) => requests.post(`/projects/${id}/members`, {username, role, version}, options),
    updateMember: (id: string, userId: string, role: string, version: number) => requests.put(`/projects/${id}/members/${userId}`, {role, version}, options),
    removeMember: (id: string, userId: string, version: number) => requests.delete(`/projects/${id}/members/${userId}?version=${version}`, options),
    targets: (projectId: string, unitId: string) => requests.get<UnitTargets>(`/projects/${projectId}/units/${unitId}/targets`, options),
    targetAssets: (projectId: string, page: number, search: string) => requests.get<{items: TargetAsset[]; total: number}>(`/projects/${projectId}/target-assets?${new URLSearchParams({current: String(page), pageSize: '10', search})}`, options),
    bindTarget: (projectId: string, unitId: string, assetId: string, version: number) => requests.post(`/projects/${projectId}/units/${unitId}/targets`, {assetId, version}, options),
    unbindTarget: (projectId: string, unitId: string, targetId: string, version: number) => requests.delete(`/projects/${projectId}/units/${unitId}/targets/${targetId}?version=${version}`, options),
    configuration: (id: string) => requests.get<ProjectConfiguration>(`/projects/${id}/configuration`, options),
    catalog: () => requests.get<ConfigurationCatalog>('/projects/catalog', options),
    saveConfiguration: (projectId: string, kind: ConfigurationKind, input: ComponentInput | EnvironmentInput | UnitInput, id?: string) =>
        id ? requests.put(`/projects/${projectId}/${kind}/${id}`, input, options) : requests.post(`/projects/${projectId}/${kind}`, input, options),
    deleteConfiguration: (projectId: string, kind: ConfigurationKind, id: string, version: number) =>
        requests.delete(`/projects/${projectId}/${kind}/${id}?version=${version}`, options),
    list: (page: number, status: string, search: string) => requests.get<{items: Project[]; total: number}>(
        `/projects?${new URLSearchParams({page: String(page), status, search})}`, options),
    create: (input: ProjectInput) => requests.post<Project>('/projects', input, options),
    update: (id: string, input: ProjectInput) => requests.put<Project>(`/projects/${id}`, input, options),
    archive: (project: Project) => requests.post<Project>(`/projects/${project.id}/archive`, {
        version: project.version, archived: !project.archived,
    }, options),
};

export interface ReleasePlanInput {promotionSourcePlanId?: string; name: string; unitId: string; releaseVersionId: string; manifestSha256: string; unitVersion: number; componentVersion: number; environmentVersion: number}
export interface ProjectBuild {commitSha?: string; workflowSha?: string; id: string; sourceId: string; sourceVersion: number; state: 'submitting' | 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown' | 'rejected'; queueId: number; number: number; version: number; cancelAttempts: number; cancelAt: string | null; quarantined: boolean; createdAt: string; updatedAt: string}
export interface ReleasePlan {rolloutEligible?: boolean; promotionSourcePlanId?: string; id: string; name: string; unitId: string; releaseVersionId: string; status: 'draft'; snapshotSha256: string; targetCount: number; createdAt: string}
export interface PlanSnapshot {version: number; projectId: string; releaseVersionId: string; manifestSha256: string; unit: DeploymentUnit; component: ProjectComponent; environment: ProjectEnvironment; runtime: RuntimeConfig | null; variables: EnvironmentVariable[]; artifact: ReleaseVersionDetail['manifest']['items'][number]; targets: {bindingId: string; assetId?: string}[]}
export interface ReleasePlanDetail extends ReleasePlan {snapshot: PlanSnapshot; configurationChanged: boolean; canEdit: boolean; ready: false; targets: {bindingId: string; asset?: TargetAsset}[]; snapshotRedacted: boolean}
export interface PreflightCheck {code: string; status: 'passed' | 'blocked' | 'unknown'; message: string}
export interface PreflightReport {id: string; planId: string; snapshotSha256: string; projectVersion: number; checkedAt: string; expiresAt: string; expired: boolean; contextChanged: boolean; checkedByMe: boolean; ready: false; redacted: boolean; currentTargets: {bindingId: string; asset?: TargetAsset}[]; evidence: {version: number; scope: string; checks: PreflightCheck[]; targets: {bindingId: string; assetId?: string; checks: PreflightCheck[]}[]; platformReport: PlatformReport | null}}
export interface PreflightReports {items: PreflightReport[]; canRun: boolean; maxCount: number}
export interface ProbeRun {id: string; planId: string; snapshotSha256: string; state: 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled' | 'unknown'; reason: string; createdAt: string; queueUntil: string; startedAt: string | null; deadline: string | null; endedAt: string | null; asset: TargetAsset | null; evidence: {platform: {os: string; architecture: string}; serviceManager: string; iisModulePresent?: boolean} | null; failureCode?: string; redacted: boolean; canStart: boolean; canCancel: boolean; canReconcile: boolean; reconciledAt: string | null; reconciledByMe: boolean; reconciliationNote?: string}
export interface ProbeRuns {items: ProbeRun[]; total: number; pageSize: number; canCreate: boolean; maxCount: number}
export interface ProbeEvent {sequence: number; fromState: ProbeRun['state'] | ''; toState: ProbeRun['state']; reason: string; createdAt: string}
export interface ProbeRunDetail extends ProbeRun {events: ProbeEvent[]}
