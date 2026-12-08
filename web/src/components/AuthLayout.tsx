import type { ReactNode } from 'react';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { cn } from '@/lib/utils';
import { BrandMark } from './BrandMark';

/** Centered card used by the login, setup and forced password-change screens. */
export function AuthLayout({
  title,
  description,
  children,
  footer,
  wide = false,
}: {
  title: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
}) {
  return (
    <div className="flex min-h-full flex-col items-center justify-center gap-6 bg-gradient-to-b from-background to-muted/60 px-4 py-10">
      <BrandMark size="lg" />
      <Card className={cn('w-full', wide ? 'max-w-2xl' : 'max-w-sm')}>
        <CardHeader>
          <CardTitle className="text-xl">{title}</CardTitle>
          {description && <CardDescription>{description}</CardDescription>}
        </CardHeader>
        <CardContent>{children}</CardContent>
      </Card>
      {footer && <div className="text-sm text-muted-foreground">{footer}</div>}
    </div>
  );
}
