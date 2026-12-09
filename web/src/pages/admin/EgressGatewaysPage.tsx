import { Link } from '@tanstack/react-router';
import { ExternalLink, Eye, Pencil, Plus, RefreshCw, RotateCcw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useGroups } from '@/api/admin';
import {
  useCheckEgressGateway,
  useDeleteEgressGateway,
  useEgressGateways,
  useRestartEgressGateway,
} from '@/api/network';
import type { EgressGateway } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { useNow } from '@/lib/useNow';
import { formatDateTime, formatRelative } from '@/lib/utils';
import { GATEWAY_KIND_LABELS, GatewayStatusBadge, GLUETUN_DOCS_URL } from './network/GatewayStatus';
import { explainInUse } from './network/helpers';
import { NetworkHeader, useNetworkAccess } from './network/NetworkHeader';

export function EgressGatewaysPage() {
  const gateways = useEgressGateways({ poll: true });
  const groups = useGroups(useCan()('groups.view'));
  const check = useCheckEgressGateway();
  const restart = useRestartEgressGateway();
  const del = useDeleteEgressGateway();
  const { canManage, readOnlyNote } = useNetworkAccess();
  const now = useNow(30_000);
  const [restarting, setRestarting] = useState<EgressGateway | null>(null);
  const [deleting, setDeleting] = useState<EgressGateway | null>(null);

  const groupName = new Map((groups.data ?? []).map((g) => [g.id, g.name]));
  const list = [...(gateways.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));
  const checking = (id: string) => check.isPending && check.variables === id;

  return (
    <div>
      <NetworkHeader
        description={
          <>
            Send session traffic out through a VPN (a gluetun container webtopUI runs) or an existing proxy. Assign one
            with the <em>Egress gateway</em> setting, or let users choose.{' '}
            <a
              href={GLUETUN_DOCS_URL}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-0.5 text-primary hover:underline"
            >
              gluetun provider guides
              <ExternalLink className="size-3" aria-hidden />
            </a>
            {readOnlyNote}
          </>
        }
        actions={
          canManage && (
            <Link to="/admin/network/gateways/new" className={buttonVariants()} data-testid="gateway-create">
              <Plus aria-hidden />
              New gateway
            </Link>
          )
        }
      />
      <ErrorAlert error={gateways.error} onRetry={() => void gateways.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Kind</TableHead>
            <TableHead>Status</TableHead>
            <TableHead>Public IP</TableHead>
            <TableHead>Checked</TableHead>
            <TableHead className="text-right">Sessions</TableHead>
            <TableHead>Users choose</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {gateways.isPending && (
            <TableEmpty colSpan={8}>
              <Spinner label="Loading gateways…" />
            </TableEmpty>
          )}
          {gateways.data && list.length === 0 && (
            <TableEmpty colSpan={8}>No egress gateways. Sessions reach the internet through the Docker host.</TableEmpty>
          )}
          {list.map((g) => (
            <TableRow key={g.id} data-testid="row" data-id={g.id} data-name={g.name} data-status={g.status}>
              <TableCell>
                <Link
                  to="/admin/network/gateways/$gatewayId"
                  params={{ gatewayId: g.id }}
                  className="font-medium hover:underline"
                >
                  {g.name}
                </Link>
                {g.description && <div className="max-w-xs truncate text-xs text-muted-foreground">{g.description}</div>}
              </TableCell>
              <TableCell>
                <Badge variant="outline">{GATEWAY_KIND_LABELS[g.kind] ?? g.kind}</Badge>
              </TableCell>
              <TableCell className="max-w-64">
                <GatewayStatusBadge status={g.status} />
                {g.status_message && (
                  <div className="mt-0.5 truncate text-xs text-muted-foreground" title={g.status_message}>
                    {g.status_message}
                  </div>
                )}
              </TableCell>
              <TableCell className="font-mono text-xs">{g.public_ip || <span className="text-muted-foreground">—</span>}</TableCell>
              <TableCell className="whitespace-nowrap" title={formatDateTime(g.checked_at)}>
                {g.checked_at ? formatRelative(g.checked_at, now) : <span className="text-muted-foreground">Never</span>}
              </TableCell>
              <TableCell className="text-right tabular-nums">{g.sessions_running}</TableCell>
              <TableCell className="max-w-52">
                {g.user_selectable ? (
                  <div className="flex flex-wrap gap-1">
                    {g.group_ids.length === 0 && <span className="text-xs text-muted-foreground">No groups</span>}
                    {g.group_ids.map((id) => (
                      <Badge key={id} variant="secondary">
                        {groupName.get(id) ?? 'Group'}
                      </Badge>
                    ))}
                  </div>
                ) : (
                  <span className="text-xs text-muted-foreground">No</span>
                )}
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  {canManage && (
                    <Button
                      size="sm"
                      variant="outline"
                      loading={checking(g.id)}
                      disabled={!g.enabled}
                      title={g.enabled ? 'Check reachability and public address now' : 'Disabled'}
                      onClick={() =>
                        check.mutate(g.id, {
                          onSuccess: (r) =>
                            r.status === 'healthy'
                              ? toast.success(`${r.name} is healthy${r.public_ip ? ` (${r.public_ip})` : ''}.`)
                              : toast.error(`${r.name}: ${r.status_message || r.status}`),
                        })
                      }
                      data-testid="gateway-check"
                    >
                      {!checking(g.id) && <RefreshCw aria-hidden />}
                      Check
                    </Button>
                  )}
                  {canManage && g.kind === 'gluetun' && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      disabled={!g.enabled}
                      onClick={() => setRestarting(g)}
                      title="Restart the VPN container"
                      aria-label={`Restart ${g.name}`}
                      data-testid="gateway-restart"
                    >
                      <RotateCcw />
                    </Button>
                  )}
                  <Link
                    to="/admin/network/gateways/$gatewayId"
                    params={{ gatewayId: g.id }}
                    className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                    title={canManage ? 'Edit' : 'View'}
                    aria-label={`${canManage ? 'Edit' : 'View'} ${g.name}`}
                    data-testid="gateway-edit"
                  >
                    {canManage ? <Pencil /> : <Eye />}
                  </Link>
                  {canManage && (
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                      onClick={() => setDeleting(g)}
                      title="Delete"
                      aria-label={`Delete ${g.name}`}
                      data-testid="gateway-delete"
                    >
                      <Trash2 />
                    </Button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!restarting}
        onOpenChange={(o) => !o && setRestarting(null)}
        title={`Restart ${restarting?.name ?? 'gateway'}?`}
        description={`The VPN container is recreated. ${
          restarting?.sessions_running
            ? `${restarting.sessions_running} running session(s) lose their connections until it reconnects.`
            : 'No session uses it right now.'
        }`}
        confirmLabel="Restart"
        destructive={false}
        onConfirm={async () => {
          if (!restarting) return;
          await restart.mutateAsync(restarting.id);
          toast.success(`${restarting.name} is restarting.`);
        }}
      />
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete gateway ${deleting?.name ?? ''}?`}
        description="A gateway still selected in settings or used by running sessions cannot be deleted. A VPN gateway's container is removed."
        confirmLabel="Delete gateway"
        onConfirm={async () => {
          if (!deleting) return;
          await explainInUse(
            () => del.mutateAsync(deleting.id),
            'Choose another gateway (or Direct) in the settings that use it and wait for its sessions to end, then delete it.',
          );
          toast.success(`Gateway ${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
