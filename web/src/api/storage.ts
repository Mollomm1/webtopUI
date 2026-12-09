import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type {
  ProfileStorage,
  ProfileStorageInput,
  StagingConfig,
  StagingInput,
  StorageMapping,
  StorageMappingInput,
  StorageProvider,
  StorageProviderInput,
} from './types';

/* Cloud storage providers and mappings, roaming profile storage and staging pools. */

const path = (id: string) => ({ params: { path: { id } } });

/* ---------- Storage providers ---------- */

export function useStorageKinds(enabled = true) {
  return useQuery({
    queryKey: qk.admin.storageKinds,
    queryFn: () => unwrap(api.GET('/admin/storage/kinds')),
    staleTime: 5 * 60_000,
    enabled,
  });
}

export function useStorageProviders(enabled = true) {
  return useQuery({
    queryKey: qk.admin.storageProviders,
    queryFn: () => unwrap(api.GET('/admin/storage/providers')),
    enabled,
  });
}

function useStorageProviderSideEffects() {
  const qc = useQueryClient();
  return (p?: StorageProvider) => {
    if (p) qc.setQueryData<StorageProvider[]>(qk.admin.storageProviders, (old) => old?.map((x) => (x.id === p.id ? p : x)));
    void qc.invalidateQueries({ queryKey: qk.admin.storageProviders });
    // Mappings show their provider's name and kind.
    void qc.invalidateQueries({ queryKey: qk.admin.storageMappings });
  };
}

export function useCreateStorageProvider() {
  const after = useStorageProviderSideEffects();
  return useMutation({
    mutationFn: (body: StorageProviderInput) => unwrap(api.POST('/admin/storage/providers', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateStorageProvider() {
  const after = useStorageProviderSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: StorageProviderInput }) =>
      unwrap(api.PATCH('/admin/storage/providers/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteStorageProvider() {
  const qc = useQueryClient();
  const after = useStorageProviderSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/storage/providers/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<StorageProvider[]>(qk.admin.storageProviders, (old) => old?.filter((x) => x.id !== id));
      after();
    },
    meta: { silent: true },
  });
}

/* ---------- Storage mappings ---------- */

export function useStorageMappings(enabled = true) {
  return useQuery({
    queryKey: qk.admin.storageMappings,
    queryFn: () => unwrap(api.GET('/admin/storage/mappings')),
    enabled,
  });
}

function useStorageMappingSideEffects() {
  const qc = useQueryClient();
  return (m?: StorageMapping) => {
    if (m) qc.setQueryData<StorageMapping[]>(qk.admin.storageMappings, (old) => old?.map((x) => (x.id === m.id ? m : x)));
    void qc.invalidateQueries({ queryKey: qk.admin.storageMappings });
    // Providers count their mappings.
    void qc.invalidateQueries({ queryKey: qk.admin.storageProviders });
  };
}

export function useCreateStorageMapping() {
  const after = useStorageMappingSideEffects();
  return useMutation({
    mutationFn: (body: StorageMappingInput) => unwrap(api.POST('/admin/storage/mappings', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateStorageMapping() {
  const after = useStorageMappingSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: StorageMappingInput }) =>
      unwrap(api.PATCH('/admin/storage/mappings/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteStorageMapping() {
  const qc = useQueryClient();
  const after = useStorageMappingSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/storage/mappings/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<StorageMapping[]>(qk.admin.storageMappings, (old) => old?.filter((x) => x.id !== id));
      after();
    },
    meta: { silent: true },
  });
}

/** Starts the OAuth flow of a mapping and leaves the page for the provider. Errors are toasted. */
export function useConnectStorageMapping() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { auth_url } = await unwrap(api.POST('/admin/storage/mappings/{id}/connect', path(id)));
      window.location.assign(auth_url);
    },
  });
}

/* ---------- My storage (account) ---------- */

export function useMyStorage() {
  return useQuery({ queryKey: qk.account.storage, queryFn: () => unwrap(api.GET('/account/storage')) });
}

function useInvalidateMyStorage() {
  const qc = useQueryClient();
  return () => qc.invalidateQueries({ queryKey: qk.account.storage });
}

export function useCreateMyStorage() {
  const after = useInvalidateMyStorage();
  return useMutation({
    mutationFn: (body: StorageMappingInput) => unwrap(api.POST('/account/storage', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateMyStorage() {
  const after = useInvalidateMyStorage();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: StorageMappingInput }) =>
      unwrap(api.PATCH('/account/storage/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteMyStorage() {
  const after = useInvalidateMyStorage();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/account/storage/{id}', path(id))),
    onSuccess: after,
    meta: { silent: true },
  });
}

/** Starts connecting my cloud drive account and leaves the page. Errors are toasted. */
export function useConnectMyStorage() {
  return useMutation({
    mutationFn: async (id: string) => {
      const { auth_url } = await unwrap(api.POST('/account/storage/{id}/connect', path(id)));
      window.location.assign(auth_url);
    },
  });
}

/* ---------- Roaming profile storage ---------- */

export function useProfileStorage(enabled = true) {
  return useQuery({
    queryKey: qk.admin.profileStorage,
    queryFn: () => unwrap(api.GET('/admin/profile-storage')),
    enabled,
  });
}

export function useSaveProfileStorage() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: ProfileStorageInput) => unwrap(api.PUT('/admin/profile-storage', { body })),
    onSuccess: (s: ProfileStorage) => qc.setQueryData(qk.admin.profileStorage, s),
    meta: { silent: true },
  });
}

export function useTestProfileStorage() {
  return useMutation({
    mutationFn: (body: ProfileStorageInput) => unwrap(api.POST('/admin/profile-storage/test', { body })),
    meta: { silent: true },
  });
}

/* ---------- Staging pools ---------- */

/** Pools with their live counts, refreshed every 10 s. */
export function useStaging(enabled = true) {
  return useQuery({
    queryKey: qk.admin.staging,
    queryFn: () => unwrap(api.GET('/admin/staging')),
    enabled,
    refetchInterval: 10_000,
  });
}

function useStagingSideEffects() {
  const qc = useQueryClient();
  return (c?: StagingConfig) => {
    if (c) qc.setQueryData<StagingConfig[]>(qk.admin.staging, (old) => old?.map((x) => (x.id === c.id ? c : x)));
    void qc.invalidateQueries({ queryKey: qk.admin.staging });
  };
}

export function useCreateStaging() {
  const after = useStagingSideEffects();
  return useMutation({
    mutationFn: (body: StagingInput) => unwrap(api.POST('/admin/staging', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateStaging() {
  const after = useStagingSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: StagingInput }) =>
      unwrap(api.PATCH('/admin/staging/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteStaging() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/staging/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<StagingConfig[]>(qk.admin.staging, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.staging });
    },
    meta: { silent: true },
  });
}
