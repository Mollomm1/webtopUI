import { Link } from '@tanstack/react-router';
import { Pencil, Plus, PlugZap, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useAuthProviders, useDeleteAuthProvider } from '@/api/adminAccess';
import type { AuthProvider, AuthProviderKind } from '@/api/types';
import { ConfirmDialog } from '@/components/ConfirmDialog';
import { ErrorAlert } from '@/components/ErrorAlert';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button, buttonVariants } from '@/components/ui/button';
import { Spinner } from '@/components/ui/spinner';
import { Table, TableBody, TableCell, TableEmpty, TableHead, TableHeader, TableRow } from '@/components/ui/table';
import { toast } from '@/lib/toast';
import { KIND_LABELS } from './authProviders/providerFields';
import { useProviderTest } from './authProviders/useProviderTest';

const KINDS: AuthProviderKind[] = ['oidc', 'saml', 'ldap'];

export function AuthProvidersPage() {
  const providers = useAuthProviders();
  const del = useDeleteAuthProvider();
  const test = useProviderTest();
  const [deleting, setDeleting] = useState<AuthProvider | null>(null);
  const list = [...(providers.data ?? [])].sort((a, b) => a.name.localeCompare(b.name));

  return (
    <div>
      <PageHeader
        title="Sign-in providers"
        description="Let users sign in with an identity provider (OpenID Connect, SAML) or a directory (LDAP). Local accounts keep working."
        actions={KINDS.map((k) => (
          <Link
            key={k}
            to="/admin/auth-providers/new/$kind"
            params={{ kind: k }}
            className={buttonVariants({ variant: k === 'oidc' ? 'default' : 'outline' })}
            data-testid={`provider-create-${k}`}
          >
            <Plus aria-hidden />
            {k.toUpperCase()}
          </Link>
        ))}
      />
      <ErrorAlert error={providers.error} onRetry={() => void providers.refetch()} className="mb-4" />
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead>Name</TableHead>
            <TableHead>Type</TableHead>
            <TableHead>Slug</TableHead>
            <TableHead>Status</TableHead>
            <TableHead className="text-right">Actions</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {providers.isPending && (
            <TableEmpty colSpan={5}>
              <Spinner label="Loading providers…" />
            </TableEmpty>
          )}
          {providers.data && list.length === 0 && (
            <TableEmpty colSpan={5}>No sign-in providers. Users sign in with local accounts only.</TableEmpty>
          )}
          {list.map((p) => (
            <TableRow key={p.id} data-testid="row" data-id={p.id} data-name={p.name}>
              <TableCell>
                <Link
                  to="/admin/auth-providers/$providerId"
                  params={{ providerId: p.id }}
                  className="font-medium hover:underline"
                >
                  {p.name}
                </Link>
              </TableCell>
              <TableCell>
                <Badge variant="outline" title={KIND_LABELS[p.kind]}>
                  {p.kind.toUpperCase()}
                </Badge>
              </TableCell>
              <TableCell className="font-mono text-xs">{p.slug}</TableCell>
              <TableCell>
                <div className="flex flex-wrap gap-1">
                  {p.enabled ? <Badge variant="success">Enabled</Badge> : <Badge>Disabled</Badge>}
                  {p.auto_create_users && <Badge variant="outline">Creates users</Badge>}
                </div>
              </TableCell>
              <TableCell>
                <div className="flex justify-end gap-1">
                  <Button
                    size="sm"
                    variant="outline"
                    loading={test.busyId === p.id}
                    onClick={() => test.run(p)}
                    data-testid="provider-test"
                  >
                    {test.busyId !== p.id && <PlugZap aria-hidden />}
                    Test
                  </Button>
                  <Link
                    to="/admin/auth-providers/$providerId"
                    params={{ providerId: p.id }}
                    className={buttonVariants({ variant: 'ghost', size: 'icon-sm' })}
                    title="Edit"
                    aria-label={`Edit ${p.name}`}
                    data-testid="provider-edit"
                  >
                    <Pencil />
                  </Link>
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    className="text-destructive hover:bg-destructive/10 hover:text-destructive"
                    onClick={() => setDeleting(p)}
                    title="Delete"
                    aria-label={`Delete ${p.name}`}
                    data-testid="provider-delete"
                  >
                    <Trash2 />
                  </Button>
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(null)}
        title={`Delete ${deleting?.name ?? 'provider'}?`}
        description="Its users can no longer sign in until they get a password or another provider. Group mappings to it are removed."
        confirmLabel="Delete provider"
        onConfirm={async () => {
          if (!deleting) return;
          await del.mutateAsync(deleting.id);
          toast.success(`${deleting.name} deleted.`);
        }}
      />
    </div>
  );
}
