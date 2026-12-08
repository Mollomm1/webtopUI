import { Link, Outlet } from '@tanstack/react-router';
import { ShieldAlert } from 'lucide-react';
import { buttonVariants } from '@/components/ui/button';
import { useIsAdmin } from '@/lib/auth';

/** Guards /admin/* for the admin role. */
export function AdminLayout() {
  const isAdmin = useIsAdmin();
  if (!isAdmin) {
    return (
      <div className="mx-auto flex max-w-md flex-col items-center gap-3 py-16 text-center">
        <ShieldAlert className="size-10 text-muted-foreground" aria-hidden />
        <h1 className="text-xl font-semibold">Administrators only</h1>
        <p className="text-sm text-muted-foreground">Your account does not have access to the admin console.</p>
        <Link to="/" className={buttonVariants({ variant: 'outline' })}>
          Back to dashboard
        </Link>
      </div>
    );
  }
  return <Outlet />;
}
