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

export function useIsAdmin(): boolean {
  return useAuth().me.user.role === 'admin';
}
