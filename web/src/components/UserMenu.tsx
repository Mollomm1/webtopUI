import { useNavigate } from '@tanstack/react-router';
import { BookOpenText, ChevronDown, Cloud, HardDrive, KeyRound, LogOut, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { Badge } from '@/components/ui/badge';
import { buttonVariants } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import {
  DropdownMenu,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
} from '@/components/ui/dropdown-menu';
import { useAuth } from '@/lib/auth';
import { useSignOut } from '@/lib/signOut';
import { toast } from '@/lib/toast';
import { ChangePasswordForm } from './ChangePasswordForm';

export function UserMenu() {
  const { me, info } = useAuth();
  const { user } = me;
  const navigate = useNavigate();
  const { signOut } = useSignOut();
  const [changing, setChanging] = useState(false);
  const name = user.display_name || user.username;
  const isLocal = user.realm === 'local';

  return (
    <>
      <DropdownMenu
        trigger={
          <>
            <span className="flex size-7 items-center justify-center rounded-full bg-primary/15 text-xs font-semibold text-primary uppercase">
              {name.slice(0, 1)}
            </span>
            <span className="hidden max-w-40 truncate sm:inline">{name}</span>
            <ChevronDown className="size-4 opacity-60" aria-hidden />
          </>
        }
        triggerProps={{
          className: buttonVariants({ variant: 'ghost', className: 'h-9 gap-2 px-2' }),
          'aria-label': 'User menu',
          'data-testid': 'user-menu',
        }}
      >
        <DropdownMenuLabel>
          <div className="flex items-center justify-between gap-2">
            <span className="truncate font-medium">{name}</span>
            <Badge variant={user.role === 'admin' ? 'default' : 'secondary'}>{user.role}</Badge>
          </div>
          <div className="truncate text-xs text-muted-foreground">
            {user.email || user.username}
            {user.provider_name && ` · ${user.provider_name}`}
          </div>
        </DropdownMenuLabel>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={() => void navigate({ to: '/account/security' })} data-testid="menu-security">
          <ShieldCheck /> Security
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => void navigate({ to: '/account/profiles' })} data-testid="menu-profiles">
          <HardDrive /> Profiles
        </DropdownMenuItem>
        <DropdownMenuItem onSelect={() => void navigate({ to: '/account/storage' })} data-testid="menu-storage">
          <Cloud /> Storage
        </DropdownMenuItem>
        {isLocal && (
          <DropdownMenuItem onSelect={() => setChanging(true)} data-testid="change-password">
            <KeyRound /> Change password
          </DropdownMenuItem>
        )}
        <DropdownMenuItem onSelect={() => void navigate({ to: '/api-docs' })} data-testid="menu-api">
          <BookOpenText /> API
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={signOut} data-testid="logout">
          <LogOut /> Sign out
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <div className="px-2 py-1 text-[11px] text-muted-foreground">webtopUI {info.version}</div>
      </DropdownMenu>

      <Dialog open={changing} onOpenChange={setChanging}>
        <DialogHeader>
          <DialogTitle>Change password</DialogTitle>
          <DialogDescription>Other devices may need to sign in again.</DialogDescription>
        </DialogHeader>
        <ChangePasswordForm
          onCancel={() => setChanging(false)}
          onDone={() => {
            setChanging(false);
            toast.success('Password changed.');
          }}
        />
      </Dialog>
    </>
  );
}
