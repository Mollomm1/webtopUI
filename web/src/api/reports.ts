import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { api, unwrap } from './client';
import { qk, type ReportPeriod } from './keys';
import type { ConcurrencyReport, UsageReport } from './types';

/* Usage and concurrency reports, and running time against usage limits. */

export type UsageGroupBy = 'user' | 'workspace' | 'image' | 'group' | 'day';
export type ConcurrencyBucket = 'hour' | 'day';

export function useUsageReport(params: ReportPeriod & { group_by: UsageGroupBy }) {
  return useQuery({
    queryKey: qk.admin.usageReport(params),
    // The endpoint also speaks CSV; with format=json the body is the JSON report.
    queryFn: async () =>
      (await unwrap(api.GET('/admin/reports/usage', { params: { query: { ...params, format: 'json' } } }))) as UsageReport,
    placeholderData: keepPreviousData,
  });
}

export function useConcurrencyReport(params: ReportPeriod & { bucket: ConcurrencyBucket }) {
  return useQuery({
    queryKey: qk.admin.concurrencyReport(params),
    queryFn: async () =>
      (await unwrap(
        api.GET('/admin/reports/concurrency', { params: { query: { ...params, format: 'json' } } }),
      )) as ConcurrencyReport,
    placeholderData: keepPreviousData,
  });
}

/** Same-origin URL of a report as CSV (the login cookie authenticates a plain link). */
export function reportCsvUrl(report: 'usage' | 'concurrency', query: Record<string, string>): string {
  const qs = new URLSearchParams({ ...query, format: 'csv' });
  return `/api/v1/admin/reports/${report}?${qs.toString()}`;
}

/** The signed-in user's running time against their limits. */
export function useMyUsage() {
  return useQuery({
    queryKey: qk.account.usage,
    queryFn: () => unwrap(api.GET('/account/usage')),
    refetchInterval: 60_000,
    staleTime: 30_000,
  });
}

export function useUserUsage(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.userUsage(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/users/{id}/usage', { params: { path: { id: id! } } })),
    enabled: !!id,
  });
}
