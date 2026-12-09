import { Loader2 } from 'lucide-react';
import type { EgressGatewayKind, EgressGatewayStatus } from '@/api/types';
import { Badge, type BadgeVariant } from '@/components/ui/badge';

const STATUS: Record<EgressGatewayStatus, { label: string; variant: BadgeVariant }> = {
  healthy: { label: 'Healthy', variant: 'success' },
  starting: { label: 'Starting', variant: 'info' },
  unhealthy: { label: 'Unhealthy', variant: 'warning' },
  error: { label: 'Error', variant: 'destructive' },
  disabled: { label: 'Disabled', variant: 'secondary' },
  unknown: { label: 'Unknown', variant: 'outline' },
};

export function GatewayStatusBadge({ status }: { status: EgressGatewayStatus }) {
  const s = STATUS[status] ?? STATUS.unknown;
  return (
    <Badge variant={s.variant} data-testid="gateway-status" data-status={status}>
      {status === 'starting' && <Loader2 className="animate-spin" aria-hidden />}
      {s.label}
    </Badge>
  );
}

export const GATEWAY_KIND_LABELS: Record<EgressGatewayKind, string> = {
  gluetun: 'VPN (gluetun)',
  proxy: 'Proxy',
};

/** Where gluetun documents its providers and variables. */
export const GLUETUN_DOCS_URL = 'https://github.com/qdm12/gluetun-wiki/tree/main/setup/providers';
