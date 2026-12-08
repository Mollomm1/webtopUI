import { fromPairs, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
import type { ExecHook, ExecHooks, LaunchField, RunOverride } from '@/api/types';

/* Editable shapes of the workspace sub-objects, and conversions to the API. */

export const HOOK_KEYS = ['first_launch', 'assign', 'go'] as const;
export type HookKey = (typeof HOOK_KEYS)[number];

export interface HookDraft {
  enabled: boolean;
  command: string;
  user: ExecHook['user'];
  timeout: string;
}

export type HookDrafts = Record<HookKey, HookDraft>;

export function hooksFromApi(hooks: ExecHooks | null | undefined): HookDrafts {
  const one = (h: ExecHook | null | undefined): HookDraft => ({
    enabled: !!h,
    command: h?.command ?? '',
    user: h?.user ?? 'user',
    timeout: String(h?.timeout_seconds ?? 60),
  });
  return { first_launch: one(hooks?.first_launch), assign: one(hooks?.assign), go: one(hooks?.go) };
}

/** Disabled hooks are sent as null so they are removed. */
export function hooksToApi(drafts: HookDrafts): ExecHooks {
  const out: ExecHooks = {};
  for (const k of HOOK_KEYS) {
    const d = drafts[k];
    out[k] =
      d.enabled && d.command.trim()
        ? { command: d.command, user: d.user, timeout_seconds: Math.max(1, Math.min(600, Number(d.timeout) || 60)) }
        : null;
  }
  return out;
}

export interface LaunchFieldDraft extends LaunchField {
  id: number;
}

let nextFieldId = 1;

export function newLaunchField(existingKeys: string[]): LaunchFieldDraft {
  let n = existingKeys.length + 1;
  while (existingKeys.includes(`field_${n}`)) n++;
  return {
    id: nextFieldId++,
    key: `field_${n}`,
    label: '',
    description: '',
    type: 'text',
    options: [],
    required: false,
    default: '',
    env: '',
    max_length: 0,
  };
}

export function launchFormFromApi(fields: LaunchField[] | null | undefined): LaunchFieldDraft[] {
  return (fields ?? []).map((f) => ({ ...f, options: f.options ?? [], id: nextFieldId++ }));
}

export function launchFormToApi(fields: LaunchFieldDraft[]): LaunchField[] {
  return fields.map(({ id: _id, ...f }) => ({
    ...f,
    key: f.key.trim(),
    env: f.env.trim(),
    options: f.type === 'select' ? f.options : [],
    max_length: f.type === 'text' ? Math.max(0, Math.floor(f.max_length) || 0) : 0,
  }));
}

export interface RunOverrideDraft {
  env: KeyValuePair[];
  hostname: string;
  dns: string[];
  dnsSearch: string[];
  extraHosts: string[];
  tmpfs: KeyValuePair[];
}

export function runOverrideFromApi(r: RunOverride | null | undefined): RunOverrideDraft {
  return {
    env: toPairs(r?.env),
    hostname: r?.hostname ?? '',
    dns: r?.dns ?? [],
    dnsSearch: r?.dns_search ?? [],
    extraHosts: r?.extra_hosts ?? [],
    tmpfs: toPairs(r?.tmpfs),
  };
}

export function runOverrideToApi(d: RunOverrideDraft): RunOverride {
  return {
    env: fromPairs(d.env),
    hostname: d.hostname.trim(),
    dns: d.dns,
    dns_search: d.dnsSearch,
    extra_hosts: d.extraHosts,
    tmpfs: fromPairs(d.tmpfs),
  };
}
