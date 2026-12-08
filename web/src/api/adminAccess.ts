import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type { ApiKey, AuthProvider, AuthProviderInput, CreateApiKeyRequest, Role, RoleInput } from './types';

/* Roles, sign-in providers and API keys. */

const path = (id: string) => ({ params: { path: { id } } });

/* ---------- Permissions & roles ---------- */

export function usePermissions(enabled = true) {
  return useQuery({
    queryKey: qk.admin.permissions,
    queryFn: () => unwrap(api.GET('/admin/permissions')),
    staleTime: 5 * 60_000,
    enabled,
  });
}

export function useRoles(enabled = true) {
  return useQuery({ queryKey: qk.admin.roles, queryFn: () => unwrap(api.GET('/admin/roles')), enabled });
}

export function useRole(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.role(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/roles/{id}', path(id!))),
    enabled: !!id,
  });
}

function useRoleSideEffects() {
  const qc = useQueryClient();
  return (r?: Role) => {
    if (r) qc.setQueryData(qk.admin.role(r.id), r);
    void qc.invalidateQueries({ queryKey: qk.admin.roles });
    // role_ids on groups, and possibly my own permissions.
    void qc.invalidateQueries({ queryKey: qk.admin.groups });
    void qc.invalidateQueries({ queryKey: qk.me });
  };
}

export function useCreateRole() {
  const after = useRoleSideEffects();
  return useMutation({
    mutationFn: (body: RoleInput) => unwrap(api.POST('/admin/roles', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateRole() {
  const after = useRoleSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: RoleInput }) =>
      unwrap(api.PATCH('/admin/roles/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteRole() {
  const qc = useQueryClient();
  const after = useRoleSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/roles/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<Role[]>(qk.admin.roles, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.role(id), exact: true });
      after();
    },
    meta: { silent: true },
  });
}

/* ---------- Sign-in providers ---------- */

export function useAuthProviders(enabled = true) {
  return useQuery({
    queryKey: qk.admin.authProviders,
    queryFn: () => unwrap(api.GET('/admin/auth-providers')),
    enabled,
  });
}

export function useAuthProvider(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.authProvider(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/auth-providers/{id}', path(id!))),
    enabled: !!id,
  });
}

function useProviderSideEffects() {
  const qc = useQueryClient();
  return (p?: AuthProvider) => {
    if (p) qc.setQueryData(qk.admin.authProvider(p.id), p);
    void qc.invalidateQueries({ queryKey: qk.admin.authProviders });
    // The login page lists enabled providers from /info.
    void qc.invalidateQueries({ queryKey: qk.info });
  };
}

export function useCreateAuthProvider() {
  const after = useProviderSideEffects();
  return useMutation({
    mutationFn: (body: AuthProviderInput) => unwrap(api.POST('/admin/auth-providers', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateAuthProvider() {
  const after = useProviderSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: AuthProviderInput }) =>
      unwrap(api.PATCH('/admin/auth-providers/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteAuthProvider() {
  const qc = useQueryClient();
  const after = useProviderSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/auth-providers/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<AuthProvider[]>(qk.admin.authProviders, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.authProvider(id), exact: true });
      after();
    },
    meta: { silent: true },
  });
}

export function useTestAuthProvider() {
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/auth-providers/{id}/test', path(id))),
  });
}

/* ---------- API keys ---------- */

export function useApiKeys() {
  return useQuery({ queryKey: qk.admin.apiKeys, queryFn: () => unwrap(api.GET('/admin/api-keys')) });
}

export function useCreateApiKey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateApiKeyRequest) => unwrap(api.POST('/admin/api-keys', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.apiKeys }),
    meta: { silent: true },
  });
}

export function useRevokeApiKey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/api-keys/{id}', path(id))),
    onSuccess: (_d, id) => {
      const now = new Date().toISOString();
      qc.setQueryData<ApiKey[]>(qk.admin.apiKeys, (old) =>
        old?.map((k) => (k.id === id ? { ...k, revoked_at: k.revoked_at ?? now } : k)),
      );
      void qc.invalidateQueries({ queryKey: qk.admin.apiKeys });
    },
    meta: { silent: true },
  });
}
