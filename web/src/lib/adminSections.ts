import {
  Activity,
  Boxes,
  Gauge,
  KeySquare,
  LogIn,
  ScrollText,
  Settings,
  ShieldCheck,
  Users,
  UsersRound,
  type LucideIcon,
} from 'lucide-react';

export type AdminPath =
  | '/admin/dashboard'
  | '/admin/users'
  | '/admin/groups'
  | '/admin/roles'
  | '/admin/auth-providers'
  | '/admin/api-keys'
  | '/admin/workspaces'
  | '/admin/sessions'
  | '/admin/audit'
  | '/admin/settings';

export interface AdminSection {
  to: AdminPath;
  label: string;
  icon: LucideIcon;
  /** Permission needed to see the section. */
  permission: string;
  group: 'Overview' | 'Access' | 'Resources' | 'System';
  testId: string;
}

/** Admin console sections, in navigation order. */
export const ADMIN_SECTIONS: readonly AdminSection[] = [
  { to: '/admin/dashboard', label: 'Dashboard', icon: Gauge, permission: 'dashboard.view', group: 'Overview', testId: 'nav-admin-dashboard' },
  { to: '/admin/users', label: 'Users', icon: Users, permission: 'users.view', group: 'Access', testId: 'nav-admin-users' },
  { to: '/admin/groups', label: 'Groups', icon: UsersRound, permission: 'groups.view', group: 'Access', testId: 'nav-admin-groups' },
  { to: '/admin/roles', label: 'Roles', icon: ShieldCheck, permission: 'groups.view', group: 'Access', testId: 'nav-admin-roles' },
  { to: '/admin/auth-providers', label: 'Sign-in providers', icon: LogIn, permission: 'auth.manage', group: 'Access', testId: 'nav-admin-auth-providers' },
  { to: '/admin/api-keys', label: 'API keys', icon: KeySquare, permission: 'api_keys.manage', group: 'Access', testId: 'nav-admin-api-keys' },
  { to: '/admin/workspaces', label: 'Workspaces', icon: Boxes, permission: 'workspaces.view', group: 'Resources', testId: 'nav-admin-workspaces' },
  { to: '/admin/sessions', label: 'Sessions', icon: Activity, permission: 'sessions.view', group: 'Resources', testId: 'nav-admin-sessions' },
  { to: '/admin/audit', label: 'Audit log', icon: ScrollText, permission: 'audit.view', group: 'System', testId: 'nav-admin-audit' },
  { to: '/admin/settings', label: 'Settings', icon: Settings, permission: 'settings.view', group: 'System', testId: 'nav-admin-settings' },
];

/** The section a pathname belongs to (longest matching prefix). */
export function sectionForPath(pathname: string): AdminSection | undefined {
  return ADMIN_SECTIONS.filter((s) => pathname === s.to || pathname.startsWith(`${s.to}/`)).sort(
    (a, b) => b.to.length - a.to.length,
  )[0];
}
