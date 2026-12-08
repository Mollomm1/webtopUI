import { connectSession } from '@/api/sessions';
import { errorMessage } from '@/api/errors';
import { toast } from './toast';

/**
 * Open a session's desktop in a new tab.
 *
 * Must be called synchronously from a click handler: the tab is opened
 * before the (async) connect call so pop-up blockers allow it, then pointed at
 * the fresh one-time URL. `noopener` is not passed because it would make
 * window.open return null; the opener link is cut by hand instead.
 */
export function openSessionInNewTab(sessionId: string): void {
  const win = window.open('', '_blank');
  if (!win) {
    toast.error('Your browser blocked the new tab. Allow pop-ups for this site and try again.');
    return;
  }
  try {
    win.opener = null;
    win.document.title = 'Connecting…';
    const p = win.document.createElement('p');
    p.textContent = 'Connecting to your desktop…';
    p.style.cssText = 'font-family: system-ui, sans-serif; padding: 2rem; color: #64748b';
    win.document.body.appendChild(p);
  } catch {
    // Cosmetic only.
  }
  connectSession(sessionId).then(
    (url) => {
      win.location.href = url;
    },
    (err: unknown) => {
      win.close();
      toast.error(`Could not open the session: ${errorMessage(err)}`);
    },
  );
}
