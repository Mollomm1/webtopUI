import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type {
  AutoscaleConfig,
  AutoscaleConfigInput,
  AutoscaleProvider,
  AutoscaleProviderInput,
  ClusterInfo,
  Host,
  HostDetail,
  HostInput,
  JoinToken,
  JoinTokenInput,
  SchedulerSettings,
  Zone,
  ZoneInput,
} from './types';

/* Docker hosts, manager replicas, join tokens, zones and autoscaling. */

const path = (id: string) => ({ params: { path: { id } } });

/* ---------- Cluster & scheduler ---------- */

export function useCluster(enabled = true) {
  return useQuery({
    queryKey: qk.admin.cluster,
    queryFn: () => unwrap(api.GET('/admin/cluster')),
    enabled,
    refetchInterval: 15_000,
  });
}

export function useUpdateScheduler() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: SchedulerSettings) => unwrap(api.PUT('/admin/cluster/scheduler', { body })),
    onSuccess: (scheduler) => {
      qc.setQueryData<ClusterInfo>(qk.admin.cluster, (old) => (old ? { ...old, scheduler } : old));
      void qc.invalidateQueries({ queryKey: qk.admin.cluster });
    },
    meta: { silent: true },
  });
}

/* ---------- Hosts ---------- */

/** Hosts with their status and load, refreshed every 10 s. */
export function useHosts(enabled = true) {
  return useQuery({
    queryKey: qk.admin.hosts,
    queryFn: () => unwrap(api.GET('/admin/hosts')),
    enabled,
    refetchInterval: 10_000,
  });
}

export function useHost(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.host(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/hosts/{id}', path(id!))),
    enabled: !!id,
    refetchInterval: 10_000,
  });
}

export function useHostMetrics(id: string | undefined, hours: number) {
  return useQuery({
    queryKey: qk.admin.hostMetrics(id ?? '', hours),
    queryFn: () => unwrap(api.GET('/admin/hosts/{id}/metrics', { params: { path: { id: id! }, query: { hours } } })),
    enabled: !!id,
    refetchInterval: 60_000,
  });
}

function useHostSideEffects() {
  const qc = useQueryClient();
  return (h?: Host) => {
    if (h) {
      qc.setQueryData<Host[]>(qk.admin.hosts, (old) => old?.map((x) => (x.id === h.id ? h : x)));
      qc.setQueryData<HostDetail>(qk.admin.host(h.id), (old) => (old ? { ...old, host: h } : old));
    }
    void qc.invalidateQueries({ queryKey: qk.admin.hosts });
  };
}

export function useUpdateHost() {
  const after = useHostSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: HostInput }) =>
      unwrap(api.PATCH('/admin/hosts/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useRevokeHost() {
  const after = useHostSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.POST('/admin/hosts/{id}/revoke', path(id))),
    onSuccess: () => after(),
    meta: { silent: true },
  });
}

export function useDeleteHost() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/hosts/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<Host[]>(qk.admin.hosts, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.host(id), exact: true });
      void qc.invalidateQueries({ queryKey: qk.admin.hosts });
    },
    meta: { silent: true },
  });
}

/* ---------- Join tokens ---------- */

export function useJoinTokens(enabled = true) {
  return useQuery({ queryKey: qk.admin.joinTokens, queryFn: () => unwrap(api.GET('/admin/join-tokens')), enabled });
}

export function useCreateJoinToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: JoinTokenInput) => unwrap(api.POST('/admin/join-tokens', { body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.joinTokens }),
    meta: { silent: true },
  });
}

export function useDeleteJoinToken() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/join-tokens/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<JoinToken[]>(qk.admin.joinTokens, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.joinTokens });
    },
    meta: { silent: true },
  });
}

/* ---------- Zones ---------- */

/** Needs hosts.view, hosts.manage, settings.view or groups.view. */
export function useZones(enabled = true) {
  return useQuery({ queryKey: qk.admin.zones, queryFn: () => unwrap(api.GET('/admin/zones')), enabled });
}

function useZoneSideEffects() {
  const qc = useQueryClient();
  return (z?: Zone) => {
    if (z) qc.setQueryData<Zone[]>(qk.admin.zones, (old) => old?.map((x) => (x.id === z.id ? z : x)));
    void qc.invalidateQueries({ queryKey: qk.admin.zones });
    // Host rows carry their zone's name.
    void qc.invalidateQueries({ queryKey: qk.admin.hosts });
    void qc.invalidateQueries({ queryKey: qk.zones });
  };
}

export function useCreateZone() {
  const after = useZoneSideEffects();
  return useMutation({
    mutationFn: (body: ZoneInput) => unwrap(api.POST('/admin/zones', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateZone() {
  const after = useZoneSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: ZoneInput }) =>
      unwrap(api.PATCH('/admin/zones/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteZone() {
  const qc = useQueryClient();
  const after = useZoneSideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/zones/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<Zone[]>(qk.admin.zones, (old) => old?.filter((x) => x.id !== id));
      after();
    },
    meta: { silent: true },
  });
}

/** Zones the signed-in user may pick at launch. */
export function useMyZones(enabled = true) {
  return useQuery({
    queryKey: qk.zones,
    queryFn: () => unwrap(api.GET('/zones')),
    enabled,
    staleTime: 60_000,
  });
}

/* ---------- Autoscaling ---------- */

export function useAutoscaleKinds(enabled = true) {
  return useQuery({
    queryKey: qk.admin.autoscaleKinds,
    queryFn: () => unwrap(api.GET('/admin/autoscale/kinds')),
    staleTime: 5 * 60_000,
    enabled,
  });
}

export function useAutoscaleProviders(enabled = true) {
  return useQuery({
    queryKey: qk.admin.autoscaleProviders,
    queryFn: () => unwrap(api.GET('/admin/autoscale/providers')),
    enabled,
  });
}

function useAutoscaleProviderSideEffects() {
  const qc = useQueryClient();
  return (p?: AutoscaleProvider) => {
    if (p) {
      qc.setQueryData<AutoscaleProvider[]>(qk.admin.autoscaleProviders, (old) =>
        old?.map((x) => (x.id === p.id ? p : x)),
      );
    }
    void qc.invalidateQueries({ queryKey: qk.admin.autoscaleProviders });
  };
}

export function useCreateAutoscaleProvider() {
  const after = useAutoscaleProviderSideEffects();
  return useMutation({
    mutationFn: (body: AutoscaleProviderInput) => unwrap(api.POST('/admin/autoscale/providers', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateAutoscaleProvider() {
  const after = useAutoscaleProviderSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: AutoscaleProviderInput }) =>
      unwrap(api.PATCH('/admin/autoscale/providers/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteAutoscaleProvider() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/autoscale/providers/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<AutoscaleProvider[]>(qk.admin.autoscaleProviders, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.autoscaleProviders });
    },
    meta: { silent: true },
  });
}

/** Configurations with their last action, refreshed every 15 s. */
export function useAutoscaleConfigs(enabled = true) {
  return useQuery({
    queryKey: qk.admin.autoscaleConfigs,
    queryFn: () => unwrap(api.GET('/admin/autoscale/configs')),
    enabled,
    refetchInterval: 15_000,
  });
}

function useAutoscaleConfigSideEffects() {
  const qc = useQueryClient();
  return (c?: AutoscaleConfig) => {
    if (c) {
      qc.setQueryData<AutoscaleConfig[]>(qk.admin.autoscaleConfigs, (old) => old?.map((x) => (x.id === c.id ? c : x)));
      void qc.invalidateQueries({ queryKey: qk.admin.autoscalePreview(c.id) });
    }
    void qc.invalidateQueries({ queryKey: qk.admin.autoscaleConfigs });
  };
}

export function useCreateAutoscaleConfig() {
  const after = useAutoscaleConfigSideEffects();
  return useMutation({
    mutationFn: (body: AutoscaleConfigInput) => unwrap(api.POST('/admin/autoscale/configs', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateAutoscaleConfig() {
  const after = useAutoscaleConfigSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: AutoscaleConfigInput }) =>
      unwrap(api.PATCH('/admin/autoscale/configs/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteAutoscaleConfig() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/autoscale/configs/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<AutoscaleConfig[]>(qk.admin.autoscaleConfigs, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.autoscalePreview(id), exact: true });
      void qc.invalidateQueries({ queryKey: qk.admin.autoscaleConfigs });
    },
    meta: { silent: true },
  });
}

/** What the autoscaler would do now (talks to the provider; fetched on demand). */
export function useAutoscalePreview(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.autoscalePreview(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/autoscale/configs/{id}/preview', path(id!))),
    enabled: !!id,
    staleTime: 0,
    gcTime: 0,
  });
}
