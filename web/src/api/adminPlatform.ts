import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk, type AuditFilters } from './keys';
import type { Branding, Info, Mapping, MappingInput } from './types';

/* Mappings, branding, audit log and dashboard figures. */

/* ---------- Mappings ---------- */

export function useMappings() {
  return useQuery({ queryKey: qk.admin.mappings, queryFn: () => unwrap(api.GET('/admin/mappings')) });
}

export function useCreateMapping() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: MappingInput) => unwrap(api.POST('/admin/mappings', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.mappings }),
    meta: { silent: true },
  });
}

export function useUpdateMapping() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: MappingInput }) =>
      unwrap(api.PATCH('/admin/mappings/{id}', { params: { path: { id } }, body })),
    onSuccess: (m) => {
      qc.setQueryData<Mapping[]>(qk.admin.mappings, (old) => old?.map((x) => (x.id === m.id ? m : x)));
      void qc.invalidateQueries({ queryKey: qk.admin.mappings });
    },
    meta: { silent: true },
  });
}

export function useDeleteMapping() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/mappings/{id}', { params: { path: { id } } })),
    onSuccess: (_d, id) => {
      qc.setQueryData<Mapping[]>(qk.admin.mappings, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.mappings });
    },
    meta: { silent: true },
  });
}

/* ---------- Branding ---------- */

export function useSaveBranding() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: Branding) => unwrap(api.PUT('/admin/branding', { body })),
    onSuccess: (branding) => {
      qc.setQueryData<Info>(qk.info, (old) => (old ? { ...old, branding } : old));
    },
    meta: { silent: true },
  });
}

/* ---------- Audit ---------- */

export function useAudit(filters: AuditFilters) {
  return useInfiniteQuery({
    queryKey: qk.admin.audit(filters),
    initialPageParam: undefined as number | undefined,
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET('/admin/audit', {
          params: {
            query: {
              limit: 100,
              before: pageParam,
              action: filters.action || undefined,
              actor: filters.actor || undefined,
              target: filters.target || undefined,
            },
          },
        }),
      ),
    getNextPageParam: (last) => last.next_before ?? undefined,
  });
}

/* ---------- Dashboard ---------- */

export function useStats(days: number) {
  return useQuery({
    queryKey: qk.admin.stats(days),
    queryFn: () => unwrap(api.GET('/admin/stats', { params: { query: { days } } })),
    refetchInterval: 30_000,
  });
}
