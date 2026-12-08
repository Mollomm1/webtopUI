import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type {
  CreateUserRequest,
  Group,
  GroupInput,
  PolicyValues,
  RegistryEntry,
  UpdateUserRequest,
  User,
  Workspace,
  WorkspaceInput,
} from './types';

const path = (id: string) => ({ params: { path: { id } } });

/* ---------- Policy definitions & system settings ---------- */

export function usePolicyDefinitions() {
  return useQuery({
    queryKey: qk.admin.policyDefinitions,
    queryFn: () => unwrap(api.GET('/admin/policy-definitions')),
    staleTime: 5 * 60_000,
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

export function useUsers() {
  return useQuery({ queryKey: qk.admin.users, queryFn: () => unwrap(api.GET('/admin/users')) });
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

export function useGroups() {
  return useQuery({ queryKey: qk.admin.groups, queryFn: () => unwrap(api.GET('/admin/groups')) });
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

export function useWorkspaces(options: { pollWhilePulling?: boolean } = {}) {
  return useQuery({
    queryKey: qk.admin.workspaces,
    queryFn: () => unwrap(api.GET('/admin/workspaces')),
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
    queryKey: qk.admin.sessions,
    queryFn: () => unwrap(api.GET('/admin/sessions')),
    refetchInterval: 5_000,
  });
}

export function useTerminateSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/admin/sessions/{id}', { params: { path: { id } } })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.admin.sessions });
      void qc.invalidateQueries({ queryKey: qk.sessions });
    },
    meta: { silent: true },
  });
}
