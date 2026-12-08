import type { GPUKind } from '@/api/types';

/** Workspace graphics options, in the order the form lists them. */
export const GPU_OPTIONS: {
  value: GPUKind;
  label: string;
  short: string;
  hint: string;
  devicePlaceholder?: string;
  deviceHint?: string;
}[] = [
  {
    value: 'none',
    label: 'None (software rendering)',
    short: 'CPU',
    hint: 'Rendering and video encoding run on the CPU.',
  },
  {
    value: 'dri',
    label: 'Intel / AMD (DRI render node)',
    short: 'Intel/AMD GPU',
    hint: 'Rendering and VA-API video encoding on one GPU, so frames stay on it between the two.',
    devicePlaceholder: '/dev/dri/renderD128',
    deviceHint: 'Render node on the Docker host. Empty: /dev/dri/renderD128, the first GPU.',
  },
  {
    value: 'nvidia',
    label: 'NVIDIA (Container Toolkit)',
    short: 'NVIDIA GPU',
    hint: 'Rendering and NVENC video encoding. Needs the NVIDIA Container Toolkit; not available on Alpine-based images.',
    devicePlaceholder: 'all',
    deviceHint: 'GPU indexes or UUIDs, comma-separated (e.g. 0,1). Empty: all GPUs.',
  },
];

export function gpuOption(kind: GPUKind) {
  return GPU_OPTIONS.find((o) => o.value === kind) ?? GPU_OPTIONS[0];
}

/** Compatibility-warning keys of the graphics fields (not policies). */
export const GRAPHICS_WARNING_LABELS: Record<string, string> = {
  gpu: 'GPU acceleration',
  force_wayland: 'Force Wayland',
};
