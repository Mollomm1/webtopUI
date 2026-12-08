import { useEffect } from 'react';

/*
 * Runtime branding: document title and primary color. The color overrides the
 * --primary / --ring tokens of index.css with an inline style on <html>, which
 * beats both the light and the dark theme rules.
 */

let baseTitle = 'webtopUI';
let subTitle: string | null = null;

function renderTitle() {
  document.title = subTitle ? `${subTitle} · ${baseTitle}` : baseTitle;
}

export function setBaseTitle(title: string): void {
  baseTitle = title;
  renderTitle();
}

/** Prefixes the browser tab title while the calling component is mounted. */
export function usePageTitle(title: string | null): void {
  useEffect(() => {
    subTitle = title;
    renderTitle();
    return () => {
      subTitle = null;
      renderTitle();
    };
  }, [title]);
}

const HEX = /^#([0-9a-f]{6})$/i;
const DEFAULT_THEME_COLOR = '#4f46e5';

export function isHexColor(v: string): boolean {
  return HEX.test(v);
}

/** WCAG relative luminance of #rrggbb. */
function luminance(hex: string): number {
  const n = parseInt(hex.slice(1), 16);
  const ch = [(n >> 16) & 255, (n >> 8) & 255, n & 255].map((c) => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
}

/** Text color readable on `hex`. */
export function foregroundFor(hex: string): string {
  return luminance(hex) > 0.4 ? '#111827' : '#ffffff';
}

export function applyPrimaryColor(color: string): void {
  const root = document.documentElement.style;
  const meta = document.querySelector('meta[name="theme-color"]');
  if (isHexColor(color)) {
    root.setProperty('--primary', color);
    root.setProperty('--primary-foreground', foregroundFor(color));
    root.setProperty('--ring', color);
    meta?.setAttribute('content', color);
  } else {
    root.removeProperty('--primary');
    root.removeProperty('--primary-foreground');
    root.removeProperty('--ring');
    meta?.setAttribute('content', DEFAULT_THEME_COLOR);
  }
}
