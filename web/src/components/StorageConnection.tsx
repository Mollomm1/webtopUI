import { Link2 } from 'lucide-react';
import type { StorageMapping } from '@/api/types';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';

/** Whether a cloud drive account is connected to a mapping (OAuth kinds only). */
export function StorageConnectionBadge({ mapping }: { mapping: StorageMapping }) {
  if (!mapping.oauth) return <span className="text-xs text-muted-foreground">Credentials</span>;
  return mapping.connected ? (
    <Badge variant="success" data-testid="storage-connected" data-connected="true">
      Connected
    </Badge>
  ) : (
    <Badge variant="warning" data-testid="storage-connected" data-connected="false">
      Not connected
    </Badge>
  );
}

/** Starts the provider's sign-in; the page is left for the provider and comes back with the result. */
export function StorageConnectButton({
  mapping,
  onConnect,
  pending,
}: {
  mapping: StorageMapping;
  onConnect: () => void;
  pending: boolean;
}) {
  if (!mapping.oauth) return null;
  return (
    <Button
      size="sm"
      variant={mapping.connected ? 'outline' : 'default'}
      loading={pending}
      onClick={onConnect}
      title={mapping.connected ? 'Connect another account (replaces the current one)' : 'Sign in to the account to mount'}
      data-testid="storage-connect"
    >
      {!pending && <Link2 aria-hidden />}
      {mapping.connected ? 'Reconnect' : 'Connect'}
    </Button>
  );
}
