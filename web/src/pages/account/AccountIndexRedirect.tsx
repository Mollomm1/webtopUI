import { Navigate } from '@tanstack/react-router';

/** /account has no page of its own: open the security page. */
export function AccountIndexRedirect() {
  return <Navigate to="/account/security" replace />;
}
