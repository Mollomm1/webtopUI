import { createContext, useContext } from 'react';
import type { Info, Me } from '@/api/types';

export interface AuthState {
  me: Me;
  info: Info;
}

export const AuthContext = createContext<AuthState | null>(null);

/** The signed-in user. Only usable below <AuthGate>. */
export function useAuth(): AuthState {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error('useAuth must be used below <AuthGate>');
  return ctx;
}

/** True when `permissions` grants `permission` (`*` grants everything). */
export function hasPermission(permissions: readonly string[] | undefined, permission: string): boolean {
  if (!permissions) return false;
  return permissions.includes('*') || permissions.includes(permission);
}

/** Permission check for the signed-in user: `const can = useCan(); can('users.manage')`. */
export function useCan(): (permission: string) => boolean {
  const permissions = useAuth().me.permissions;
  return (permission) => hasPermission(permissions, permission);
}
