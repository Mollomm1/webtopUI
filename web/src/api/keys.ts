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
  account: {
    mfa: ['account', 'mfa'] as const,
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
  },
};
