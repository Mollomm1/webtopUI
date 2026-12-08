import { useEffect } from 'react';
import { useBranding } from '@/api/auth';
import { applyPrimaryColor, setBaseTitle } from '@/lib/branding';

/** Applies the branding from /info (title, primary color) to the document. */
export function BrandingEffect() {
  const { page_title, primary_color } = useBranding();
  useEffect(() => setBaseTitle(page_title), [page_title]);
  useEffect(() => applyPrimaryColor(primary_color), [primary_color]);
  return null;
}
