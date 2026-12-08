export const qk = {
  info: ['info'] as const,
  me: ['me'] as const,
  catalog: ['catalog'] as const,
  sessions: ['sessions'] as const,
  session: (id: string) => ['sessions', id] as const,
  admin: {
    all: ['admin'] as const,
    policyDefinitions: ['admin', 'policy-definitions'] as const,
    settings: ['admin', 'settings'] as const,
    users: ['admin', 'users'] as const,
    groups: ['admin', 'groups'] as const,
    group: (id: string) => ['admin', 'groups', id] as const,
    workspaces: ['admin', 'workspaces'] as const,
    workspace: (id: string) => ['admin', 'workspaces', id] as const,
    registry: ['admin', 'registry'] as const,
    sessions: ['admin', 'sessions'] as const,
  },
};
