import type { RecordingStatus } from './types';

export interface HistoryParams {
  limit: number;
  offset: number;
  q?: string;
}

export interface AuditFilters {
  action?: string;
  actor?: string;
  target?: string;
}

export interface RecordingFilters {
  limit: number;
  offset: number;
  q?: string;
  user_id?: string;
  session_id?: string;
  status?: RecordingStatus;
  from?: string;
  to?: string;
}

export interface ReportPeriod {
  from: string;
  to: string;
}

export const qk = {
  info: ['info'] as const,
  me: ['me'] as const,
  openapi: ['openapi'] as const,
  catalog: ['catalog'] as const,
  sessions: ['sessions'] as const,
  sharedSessions: ['shared-sessions'] as const,
  session: (id: string) => ['sessions', id] as const,
  sessionShares: (id: string) => ['sessions', id, 'shares'] as const,
  profiles: ['profiles'] as const,
  zones: ['zones'] as const,
  account: {
    mfa: ['account', 'mfa'] as const,
    usage: ['account', 'usage'] as const,
    storage: ['account', 'storage'] as const,
  },
  admin: {
    all: ['admin'] as const,
    policyDefinitions: ['admin', 'policy-definitions'] as const,
    settings: ['admin', 'settings'] as const,
    users: ['admin', 'users'] as const,
    groups: ['admin', 'groups'] as const,
    group: (id: string) => ['admin', 'groups', id] as const,
    permissions: ['admin', 'permissions'] as const,
    roles: ['admin', 'roles'] as const,
    role: (id: string) => ['admin', 'roles', id] as const,
    authProviders: ['admin', 'auth-providers'] as const,
    authProvider: (id: string) => ['admin', 'auth-providers', id] as const,
    apiKeys: ['admin', 'api-keys'] as const,
    workspaces: ['admin', 'workspaces'] as const,
    workspace: (id: string) => ['admin', 'workspaces', id] as const,
    dockerNetworks: ['admin', 'docker-networks'] as const,
    registry: ['admin', 'registry'] as const,
    sessions: ['admin', 'sessions'] as const,
    sessionsLive: ['admin', 'sessions', 'live'] as const,
    sessionHistory: (p: HistoryParams) => ['admin', 'sessions', 'history', p] as const,
    sessionDetail: (id: string) => ['admin', 'sessions', 'detail', id] as const,
    mappings: ['admin', 'mappings'] as const,
    audit: (f: AuditFilters) => ['admin', 'audit', f] as const,
    stats: (days: number) => ['admin', 'stats', days] as const,
    userUsage: (id: string) => ['admin', 'users', id, 'usage'] as const,
    dockerRuntimes: ['admin', 'docker-runtimes'] as const,
    imageJob: (id: string) => ['admin', 'image-jobs', id] as const,
    webFilters: ['admin', 'web-filters'] as const,
    webFilter: (id: string) => ['admin', 'web-filters', id] as const,
    webCategories: ['admin', 'web-categories'] as const,
    webCategory: (name: string, q: string, limit: number) => ['admin', 'web-categories', name, q, limit] as const,
    egressGateways: ['admin', 'egress-gateways'] as const,
    egressGateway: (id: string) => ['admin', 'egress-gateways', id] as const,
    recordings: ['admin', 'recordings'] as const,
    recordingList: (f: RecordingFilters) => ['admin', 'recordings', 'list', f] as const,
    recording: (id: string) => ['admin', 'recordings', 'detail', id] as const,
    recordingStorage: ['admin', 'recording-storage'] as const,
    siemSinks: ['admin', 'siem-sinks'] as const,
    usageReport: (p: ReportPeriod & { group_by: string }) => ['admin', 'reports', 'usage', p] as const,
    concurrencyReport: (p: ReportPeriod & { bucket: string }) => ['admin', 'reports', 'concurrency', p] as const,
    cluster: ['admin', 'cluster'] as const,
    hosts: ['admin', 'hosts'] as const,
    host: (id: string) => ['admin', 'hosts', 'detail', id] as const,
    hostMetrics: (id: string, hours: number) => ['admin', 'hosts', 'metrics', id, hours] as const,
    joinTokens: ['admin', 'join-tokens'] as const,
    zones: ['admin', 'zones'] as const,
    staging: ['admin', 'staging'] as const,
    profileStorage: ['admin', 'profile-storage'] as const,
    storageKinds: ['admin', 'storage', 'kinds'] as const,
    storageProviders: ['admin', 'storage', 'providers'] as const,
    storageMappings: ['admin', 'storage', 'mappings'] as const,
    autoscaleKinds: ['admin', 'autoscale', 'kinds'] as const,
    autoscaleProviders: ['admin', 'autoscale', 'providers'] as const,
    autoscaleConfigs: ['admin', 'autoscale', 'configs'] as const,
    autoscalePreview: (id: string) => ['admin', 'autoscale', 'preview', id] as const,
  },
};
