import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk, type HistoryParams } from './keys';
import type {
  CommitRequest,
  CreateUserRequest,
  Group,
  GroupInput,
  PolicyValues,
  RegistryEntry,
  ShareMode,
  UpdateUserRequest,
  User,
  Workspace,
  WorkspaceInput,
} from './types';

const path = (id: string) => ({ params: { path: { id } } });

/* ---------- Policy definitions & system settings ---------- */

export function usePolicyDefinitions(enabled = true) {
  return useQuery({
    queryKey: qk.admin.policyDefinitions,
    queryFn: () => unwrap(api.GET('/admin/policy-definitions')),
    staleTime: 5 * 60_000,
    enabled,
  });
}

export function useSystemSettings() {
  return useQuery({
    queryKey: qk.admin.settings,
    queryFn: () => unwrap(api.GET('/admin/settings')),
  });
}

export function useSaveSystemSettings() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (values: PolicyValues) => unwrap(api.PUT('/admin/settings', { body: { values } })),
    onSuccess: (s) => qc.setQueryData(qk.admin.settings, s),
  });
}

/* ---------- Users ---------- */

export function useUsers(enabled = true) {
  return useQuery({ queryKey: qk.admin.users, queryFn: () => unwrap(api.GET('/admin/users')), enabled });
}

function useUserListUpdater() {
  const qc = useQueryClient();
  return (u: User) => {
    qc.setQueryData<User[]>(qk.admin.users, (old) => old?.map((x) => (x.id === u.id ? u : x)));
    // Group membership is denormalised on groups too.
    void qc.invalidateQueries({ queryKey: qk.admin.users });
    void qc.invalidateQueries({ queryKey: qk.admin.groups });
  };
}

export function useCreateUser() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateUserRequest) => unwrap(api.POST('/admin/users', { body })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.admin.users });
      void qc.invalidateQueries({ queryKey: qk.admin.groups });
    },
    meta: { silent: true },
  });
}

export function useUpdateUser() {
  const update = useUserListUpdater();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: UpdateUserRequest }) =>
      unwrap(api.PATCH('/admin/users/{id}', { ...path(id), body })),
    onSuccess: update,
    meta: { silent: true },
  });
}

export function useResetUserPassword() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, password, must_change_password }: { id: string; password: string; must_change_password: boolean }) =>
      unwrapVoid(api.POST('/admin/users/{id}/password', { ...path(id), body: { password, must_change_password } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.users }),
    meta: { silent: true },
  });
}

export function useUnlockUser() {
  const update = useUserListUpdater();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/users/{id}/unlock', path(id))),
    onSuccess: update,
  });
}

export function useResetUserMfa() {
  const update = useUserListUpdater();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/users/{id}/mfa/reset', path(id))),
    onSuccess: update,
    meta: { silent: true },
  });
}

export function useDeleteUser() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/users/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<User[]>(qk.admin.users, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.users });
      void qc.invalidateQueries({ queryKey: qk.admin.groups });
      void qc.invalidateQueries({ queryKey: qk.admin.sessions });
    },
    meta: { silent: true },
  });
}

/* ---------- Groups ---------- */

export function useGroups(enabled = true) {
  return useQuery({ queryKey: qk.admin.groups, queryFn: () => unwrap(api.GET('/admin/groups')), enabled });
}

export function useGroup(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.group(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/groups/{id}', path(id!))),
    enabled: !!id,
  });
}

function useGroupSideEffects() {
  const qc = useQueryClient();
  return (g?: Group) => {
    if (g) qc.setQueryData(qk.admin.group(g.id), g);
    void qc.invalidateQueries({ queryKey: qk.admin.groups });
    void qc.invalidateQueries({ queryKey: qk.admin.users });
    void qc.invalidateQueries({ queryKey: qk.admin.workspaces });
  };
}

export function useCreateGroup() {
  const after = useGroupSideEffects();
  return useMutation({
    mutationFn: (body: GroupInput) => unwrap(api.POST('/admin/groups', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateGroup() {
  const after = useGroupSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: GroupInput }) =>
      unwrap(api.PATCH('/admin/groups/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteGroup() {
  const qc = useQueryClient();
  const after = useGroupSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/groups/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<Group[]>(qk.admin.groups, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.group(id), exact: true });
      after();
    },
    meta: { silent: true },
  });
}

/* ---------- Workspaces ---------- */

export function useWorkspaces(options: { pollWhilePulling?: boolean; enabled?: boolean } = {}) {
  return useQuery({
    queryKey: qk.admin.workspaces,
    queryFn: () => unwrap(api.GET('/admin/workspaces')),
    enabled: options.enabled ?? true,
    refetchInterval: (q) =>
      options.pollWhilePulling && q.state.data?.some((w) => w.image_status === 'pulling') ? 2_000 : false,
  });
}

export function useWorkspace(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.workspace(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/workspaces/{id}', path(id!))),
    enabled: !!id,
    refetchInterval: (q) => (q.state.data?.image_status === 'pulling' ? 2_000 : false),
  });
}

function useWorkspaceSideEffects() {
  const qc = useQueryClient();
  return (w?: Workspace) => {
    if (w) {
      qc.setQueryData(qk.admin.workspace(w.id), w);
      qc.setQueryData<Workspace[]>(qk.admin.workspaces, (old) => old?.map((x) => (x.id === w.id ? w : x)));
    }
    void qc.invalidateQueries({ queryKey: qk.admin.workspaces });
    void qc.invalidateQueries({ queryKey: qk.admin.registry });
    void qc.invalidateQueries({ queryKey: qk.admin.groups });
    void qc.invalidateQueries({ queryKey: qk.catalog });
  };
}

export function useCreateWorkspace() {
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: (body: WorkspaceInput) => unwrap(api.POST('/admin/workspaces', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateWorkspace() {
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: WorkspaceInput }) =>
      unwrap(api.PATCH('/admin/workspaces/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteWorkspace() {
  const qc = useQueryClient();
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/workspaces/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<Workspace[]>(qk.admin.workspaces, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.workspace(id), exact: true });
      after();
    },
    meta: { silent: true },
  });
}

export function usePullWorkspace() {
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/workspaces/{id}/pull', path(id))),
    onSuccess: after,
  });
}

export function useCheckWorkspaceUpdate() {
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/workspaces/{id}/check-update', path(id))),
    onSuccess: after,
  });
}

export function useDockerNetworks(enabled = true) {
  return useQuery({
    queryKey: qk.admin.dockerNetworks,
    queryFn: () => unwrap(api.GET('/admin/docker-networks')),
    staleTime: 60_000,
    enabled,
  });
}

/** OCI runtimes a workspace may use, and whether this Docker host has them. */
export function useDockerRuntimes(enabled = true) {
  return useQuery({
    queryKey: qk.admin.dockerRuntimes,
    queryFn: () => unwrap(api.GET('/admin/docker-runtimes')),
    staleTime: 60_000,
    enabled,
  });
}

/* ---------- Registry ---------- */

export function useRegistry() {
  return useQuery({
    queryKey: qk.admin.registry,
    queryFn: () => unwrap(api.GET('/admin/registry')),
    staleTime: 60_000,
  });
}

export function useInstallRegistryEntry() {
  const qc = useQueryClient();
  const after = useWorkspaceSideEffects();
  return useMutation({
    mutationFn: ({ id, groupIds }: { id: string; groupIds?: string[] }) =>
      unwrap(
        api.POST('/admin/registry/{id}/install', {
          params: { path: { id } },
          body: groupIds && groupIds.length > 0 ? { group_ids: groupIds } : {},
        }),
      ),
    onSuccess: (w, { id }) => {
      qc.setQueryData<RegistryEntry[]>(qk.admin.registry, (old) =>
        old?.map((e) => (e.id === id ? { ...e, installed_workspace_id: w.id } : e)),
      );
      after(w);
    },
  });
}

/* ---------- Sessions (all users) ---------- */

export function useAllSessions() {
  return useQuery({
    queryKey: qk.admin.sessionsLive,
    queryFn: () => unwrap(api.GET('/admin/sessions')),
    refetchInterval: 5_000,
  });
}

export function useSessionHistory(params: HistoryParams) {
  return useQuery({
    queryKey: qk.admin.sessionHistory(params),
    queryFn: () =>
      unwrap(
        api.GET('/admin/sessions/history', {
          params: { query: { limit: params.limit, offset: params.offset, q: params.q || undefined } },
        }),
      ),
    placeholderData: keepPreviousData,
  });
}

export function useAdminSession(id: string) {
  return useQuery({
    queryKey: qk.admin.sessionDetail(id),
    queryFn: () => unwrap(api.GET('/admin/sessions/{id}', { params: { path: { id } } })),
    refetchInterval: 5_000,
  });
}

function useAdminSessionSideEffects() {
  const qc = useQueryClient();
  return () => {
    void qc.invalidateQueries({ queryKey: qk.admin.sessions });
    void qc.invalidateQueries({ queryKey: qk.sessions });
  };
}

export function useTerminateSession() {
  const after = useAdminSessionSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/admin/sessions/{id}', { params: { path: { id } } })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useShadowSession() {
  const after = useAdminSessionSideEffects();
  return useMutation({
    mutationFn: ({ id, mode, reason }: { id: string; mode: ShareMode; reason?: string }) =>
      unwrap(api.POST('/admin/sessions/{id}/shadow', { params: { path: { id } }, body: { mode, reason } })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useRevokeParticipant() {
  const after = useAdminSessionSideEffects();
  return useMutation({
    mutationFn: ({ sessionId, participantId }: { sessionId: string; participantId: string }) =>
      unwrapVoid(
        api.DELETE('/admin/sessions/{id}/participants/{pid}', {
          params: { path: { id: sessionId, pid: participantId } },
        }),
      ),
    onSuccess: after,
  });
}

/* ---------- Save a session as an image ---------- */

export function useCommitSession() {
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: CommitRequest }) =>
      unwrap(api.POST('/admin/sessions/{id}/commit', { params: { path: { id } }, body })),
    meta: { silent: true },
  });
}

/** Progress of a commit; polls every 2 s while it runs, and refreshes the workspaces when it is done. */
export function useImageJob(id: string | undefined) {
  const qc = useQueryClient();
  return useQuery({
    queryKey: qk.admin.imageJob(id ?? ''),
    queryFn: async () => {
      const job = await unwrap(api.GET('/admin/image-jobs/{id}', { params: { path: { id: id! } } }));
      if (job.state === 'done' && job.workspace_id) void qc.invalidateQueries({ queryKey: qk.admin.workspaces });
      return job;
    },
    enabled: !!id,
    refetchInterval: (q) => (q.state.data?.state === 'running' || !q.state.data ? 2_000 : false),
  });
}
