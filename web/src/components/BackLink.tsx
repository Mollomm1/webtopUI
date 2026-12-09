import { Link } from '@tanstack/react-router';
import { ArrowLeft } from 'lucide-react';
import type { ReactNode } from 'react';

export function BackLink({
  to,
  children,
}: {
  to:
    | '/admin/groups'
    | '/admin/workspaces'
    | '/admin/users'
    | '/admin/roles'
    | '/admin/auth-providers'
    | '/admin/sessions'
    | '/admin/recordings'
    | '/admin/hosts'
    | '/admin/network/web-filters'
    | '/admin/network/gateways'
    | '/';
  children: ReactNode;
}) {
  return (
    <Link
      to={to}
      className="mb-3 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"
    >
      <ArrowLeft className="size-4" aria-hidden />
      {children}
    </Link>
  );
}
