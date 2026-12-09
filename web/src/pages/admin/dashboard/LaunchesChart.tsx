import { useEffect, useRef, useState } from 'react';
import type { Stats } from '@/api/types';

type Day = Stats['launches_per_day'][number];

const HEIGHT = 200;
const PAD = { top: 12, right: 8, bottom: 24, left: 36 };
const MAX_BAR = 24;
const GAP = 2;

export function useWidth<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(([entry]) => setWidth(Math.floor(entry.contentRect.width)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, width] as const;
}

/** Clean tick step (1, 2, 5 × 10^n) giving about four intervals. */
export function niceStep(max: number): number {
  const raw = Math.max(1, max) / 4;
  const pow = 10 ** Math.floor(Math.log10(raw));
  const unit = raw / pow;
  const step = (unit <= 1 ? 1 : unit <= 2 ? 2 : unit <= 5 ? 5 : 10) * pow;
  return Math.max(1, Math.round(step));
}

function parseDay(date: string): Date {
  // YYYY-MM-DD as a local date (not UTC midnight, which can shift the day).
  const [y, m, d] = date.split('-').map(Number);
  return new Date(y, (m ?? 1) - 1, d ?? 1);
}

const shortDate = (date: string) => parseDay(date).toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
const longDate = (date: string) =>
  parseDay(date).toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric', year: 'numeric' });

/** Top-rounded column (4px radius at the data end, square at the baseline). */
function columnPath(x: number, y: number, w: number, h: number): string {
  if (h <= 0) return '';
  const r = Math.min(4, w / 2, h);
  return `M${x},${y + h}V${y + r}A${r},${r} 0 0 1 ${x + r},${y}H${x + w - r}A${r},${r} 0 0 1 ${x + w},${y + r}V${y + h}Z`;
}

/** Launches per day as a single-series column chart, with a hover tooltip per day. */
export function LaunchesChart({ data }: { data: Day[] }) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);

  const max = Math.max(0, ...data.map((d) => d.launches));
  const step = niceStep(max);
  const top = Math.max(step, Math.ceil(max / step) * step);
  const ticks = Array.from({ length: Math.floor(top / step) + 1 }, (_, i) => i * step);

  const plotW = Math.max(0, width - PAD.left - PAD.right);
  const plotH = HEIGHT - PAD.top - PAD.bottom;
  const band = data.length ? plotW / data.length : 0;
  const barW = Math.max(1, Math.min(MAX_BAR, band - GAP));
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH;
  const labelEvery = Math.max(1, Math.ceil(data.length / Math.max(1, Math.floor(plotW / 64))));

  const hovered = hover !== null ? data[hover] : undefined;
  const hoverX = hover !== null ? PAD.left + band * hover + band / 2 : 0;

  return (
    <div ref={ref} className="relative w-full" onMouseLeave={() => setHover(null)}>
      {width > 0 && (
        <svg
          width={width}
          height={HEIGHT}
          role="img"
          aria-label={`Launches per day, ${data.length} days, peak ${max}`}
          className="block text-muted-foreground"
        >
          {ticks.map((t) => (
            <g key={t}>
              <line
                x1={PAD.left}
                x2={width - PAD.right}
                y1={y(t)}
                y2={y(t)}
                stroke="var(--border)"
                strokeWidth={1}
                shapeRendering="crispEdges"
              />
              <text x={PAD.left - 8} y={y(t)} dy="0.32em" textAnchor="end" fontSize={11} fill="currentColor">
                {t.toLocaleString()}
              </text>
            </g>
          ))}
          {data.map((d, i) => {
            const x = PAD.left + band * i + (band - barW) / 2;
            const h = y(0) - y(d.launches);
            return (
              <g key={d.date}>
                <path
                  d={columnPath(x, y(d.launches), barW, h)}
                  fill="var(--primary)"
                  opacity={hover === null || hover === i ? 1 : 0.55}
                />
                {i % labelEvery === 0 && (
                  <text x={x + barW / 2} y={HEIGHT - 6} textAnchor="middle" fontSize={11} fill="currentColor">
                    {shortDate(d.date)}
                  </text>
                )}
                {/* Hit target: the whole day band, taller than the column. */}
                <rect
                  x={PAD.left + band * i}
                  y={PAD.top}
                  width={band}
                  height={plotH}
                  fill="transparent"
                  onMouseEnter={() => setHover(i)}
                  onFocus={() => setHover(i)}
                  onBlur={() => setHover(null)}
                  tabIndex={-1}
                />
              </g>
            );
          })}
        </svg>
      )}
      {hovered && (
        <div
          className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-md border bg-popover px-2.5 py-1.5 text-xs whitespace-nowrap text-popover-foreground shadow-md"
          style={{ left: Math.min(Math.max(hoverX, 70), width - 70), top: Math.max(0, y(hovered.launches) - 6) }}
          role="status"
        >
          <div className="text-muted-foreground">{longDate(hovered.date)}</div>
          <div className="font-semibold tabular-nums">
            {hovered.launches.toLocaleString()} launch{hovered.launches === 1 ? '' : 'es'}
          </div>
        </div>
      )}
    </div>
  );
}

/** The same data as a table, for screen readers and exact values. */
export function LaunchesTable({ data }: { data: Day[] }) {
  return (
    <table className="w-full text-sm">
      <thead>
        <tr className="text-left text-muted-foreground">
          <th className="py-1 font-medium">Day</th>
          <th className="py-1 text-right font-medium">Launches</th>
        </tr>
      </thead>
      <tbody className="divide-y">
        {[...data].reverse().map((d) => (
          <tr key={d.date}>
            <td className="py-1">{longDate(d.date)}</td>
            <td className="py-1 text-right tabular-nums">{d.launches.toLocaleString()}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
