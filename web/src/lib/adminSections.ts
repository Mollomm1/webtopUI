import {
  Activity,
  BarChart3,
  Boxes,
  Cloud,
  Gauge,
  Globe,
  KeySquare,
  LogIn,
  Send,
  ScrollText,
  Server,
  Settings,
  ShieldCheck,
  Users,
  UsersRound,
  Video,
  type LucideIcon,
} from 'lucide-react';

export type AdminPath =
  | '/admin/dashboard'
  | '/admin/reports'
  | '/admin/users'
  | '/admin/groups'
  | '/admin/roles'
  | '/admin/auth-providers'
  | '/admin/api-keys'
  | '/admin/workspaces'
  | '/admin/sessions'
  | '/admin/recordings'
  | '/admin/hosts'
  | '/admin/storage'
  | '/admin/network'
  | '/admin/audit'
  | '/admin/log-forwarding'
  | '/admin/settings';

export interface AdminSection {
  to: AdminPath;
  label: string;
  icon: LucideIcon;
  /** Permission needed to see the section. */
  permission: string;
  /** Other permissions that also open the section (read-only). */
  readPermissions?: string[];
  group: 'Overview' | 'Access' | 'Resources' | 'System';
  testId: string;
}

/** Admin console sections, in navigation order. */
export const ADMIN_SECTIONS: readonly AdminSection[] = [
  { to: '/admin/dashboard', label: 'Dashboard', icon: Gauge, permission: 'dashboard.view', group: 'Overview', testId: 'nav-admin-dashboard' },
  { to: '/admin/reports', label: 'Reports', icon: BarChart3, permission: 'reports.view', group: 'Overview', testId: 'nav-admin-reports' },
  { to: '/admin/users', label: 'Users', icon: Users, permission: 'users.view', group: 'Access', testId: 'nav-admin-users' },
  { to: '/admin/groups', label: 'Groups', icon: UsersRound, permission: 'groups.view', group: 'Access', testId: 'nav-admin-groups' },
  { to: '/admin/roles', label: 'Roles', icon: ShieldCheck, permission: 'groups.view', group: 'Access', testId: 'nav-admin-roles' },
  { to: '/admin/auth-providers', label: 'Sign-in providers', icon: LogIn, permission: 'auth.manage', group: 'Access', testId: 'nav-admin-auth-providers' },
  { to: '/admin/api-keys', label: 'API keys', icon: KeySquare, permission: 'api_keys.manage', group: 'Access', testId: 'nav-admin-api-keys' },
  { to: '/admin/workspaces', label: 'Workspaces', icon: Boxes, permission: 'workspaces.view', group: 'Resources', testId: 'nav-admin-workspaces' },
  { to: '/admin/sessions', label: 'Sessions', icon: Activity, permission: 'sessions.view', group: 'Resources', testId: 'nav-admin-sessions' },
  { to: '/admin/recordings', label: 'Recordings', icon: Video, permission: 'recordings.view', group: 'Resources', testId: 'nav-admin-recordings' },
  { to: '/admin/hosts', label: 'Hosts', icon: Server, permission: 'hosts.manage', readPermissions: ['hosts.view'], group: 'Resources', testId: 'nav-admin-hosts' },
  { to: '/admin/storage', label: 'Storage', icon: Cloud, permission: 'storage.manage', readPermissions: ['settings.view'], group: 'Resources', testId: 'nav-admin-storage' },
  { to: '/admin/network', label: 'Network', icon: Globe, permission: 'network.manage', readPermissions: ['settings.view'], group: 'Resources', testId: 'nav-admin-network' },
  { to: '/admin/audit', label: 'Audit log', icon: ScrollText, permission: 'audit.view', group: 'System', testId: 'nav-admin-audit' },
  { to: '/admin/log-forwarding', label: 'Log forwarding', icon: Send, permission: 'siem.manage', readPermissions: ['settings.view'], group: 'System', testId: 'nav-admin-log-forwarding' },
  { to: '/admin/settings', label: 'Settings', icon: Settings, permission: 'settings.view', group: 'System', testId: 'nav-admin-settings' },
];

/** The section a pathname belongs to (longest matching prefix). */
export function sectionForPath(pathname: string): AdminSection | undefined {
  return ADMIN_SECTIONS.filter((s) => pathname === s.to || pathname.startsWith(`${s.to}/`)).sort(
    (a, b) => b.to.length - a.to.length,
  )[0];
}
