import { useState, type MouseEvent } from 'react';
import type { ConcurrencyPoint, ConcurrencyReport } from '@/api/types';
import { niceStep, useWidth } from '../dashboard/LaunchesChart';

const HEIGHT = 220;
const PAD = { top: 12, right: 12, bottom: 24, left: 36 };

const hourFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
const dayFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' });
const longDayFormat = new Intl.DateTimeFormat(undefined, { weekday: 'short', month: 'short', day: 'numeric', year: 'numeric' });

export function bucketLabel(t: string, bucket: ConcurrencyReport['bucket'], long = false): string {
  const d = new Date(t);
  if (Number.isNaN(d.getTime())) return t;
  if (bucket === 'hour') return hourFormat.format(d);
  return long ? longDayFormat.format(d) : dayFormat.format(d);
}

const avgText = (v: number) => v.toLocaleString(undefined, { maximumFractionDigits: 1 });

/**
 * Peak (solid line over a light area) and average (dashed line) of running
 * sessions per bucket, on one axis, with a crosshair tooltip.
 */
export function ConcurrencyChart({ report }: { report: ConcurrencyReport }) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);
  const data = report.points;

  const max = Math.max(0, ...data.map((p) => p.peak));
  const step = niceStep(max);
  const top = Math.max(step, Math.ceil(max / step) * step);
  const ticks = Array.from({ length: Math.floor(top / step) + 1 }, (_, i) => i * step);

  const plotW = Math.max(0, width - PAD.left - PAD.right);
  const plotH = HEIGHT - PAD.top - PAD.bottom;
  const x = (i: number) => PAD.left + (data.length <= 1 ? plotW / 2 : (i / (data.length - 1)) * plotW);
  const y = (v: number) => PAD.top + plotH - (v / top) * plotH;

  const line = (get: (p: ConcurrencyPoint) => number) =>
    data.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(get(p)).toFixed(1)}`).join('');
  const peakLine = line((p) => p.peak);
  const area = data.length > 0 ? `${peakLine}L${x(data.length - 1).toFixed(1)},${y(0)}L${x(0).toFixed(1)},${y(0)}Z` : '';
  const avgLine = line((p) => p.avg);

  const labelCount = Math.max(1, Math.floor(plotW / 90));
  const labelEvery = Math.max(1, Math.ceil(data.length / labelCount));

  const onMove = (e: MouseEvent<SVGRectElement>) => {
    if (data.length === 0 || plotW <= 0) return;
    const box = e.currentTarget.getBoundingClientRect();
    const rel = (e.clientX - box.left) / box.width;
    setHover(Math.max(0, Math.min(data.length - 1, Math.round(rel * (data.length - 1)))));
  };

  const hovered = hover !== null ? data[hover] : undefined;
  const hoverX = hover !== null ? x(hover) : 0;

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-4 text-xs text-muted-foreground" aria-hidden>
        <span className="inline-flex items-center gap-1.5">
          <svg width="18" height="8">
            <line x1="1" x2="17" y1="4" y2="4" stroke="var(--primary)" strokeWidth={2} strokeLinecap="round" />
          </svg>
          Peak
        </span>
        <span className="inline-flex items-center gap-1.5">
          <svg width="18" height="8">
            <line
              x1="1"
              x2="17"
              y1="4"
              y2="4"
              stroke="var(--muted-foreground)"
              strokeWidth={2}
              strokeDasharray="4 3"
              strokeLinecap="round"
            />
          </svg>
          Average
        </span>
      </div>
      <div ref={ref} className="relative w-full" onMouseLeave={() => setHover(null)}>
        {width > 0 && (
          <svg
            width={width}
            height={HEIGHT}
            role="img"
            aria-label={`Running sessions per ${report.bucket}, ${data.length} points, peak ${report.peak}`}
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
            {data.map((p, i) =>
              i % labelEvery === 0 ? (
                <text
                  key={p.t}
                  x={x(i)}
                  y={HEIGHT - 6}
                  textAnchor={i === 0 && data.length > 1 ? 'start' : 'middle'}
                  fontSize={11}
                  fill="currentColor"
                >
                  {bucketLabel(p.t, report.bucket)}
                </text>
              ) : null,
            )}
            <path d={area} fill="var(--primary)" opacity={0.12} />
            <path d={peakLine} fill="none" stroke="var(--primary)" strokeWidth={2} strokeLinejoin="round" />
            <path
              d={avgLine}
              fill="none"
              stroke="var(--muted-foreground)"
              strokeWidth={2}
              strokeDasharray="4 3"
              strokeLinejoin="round"
            />
            {hovered && (
              <g pointerEvents="none">
                <line x1={hoverX} x2={hoverX} y1={PAD.top} y2={PAD.top + plotH} stroke="var(--border)" strokeWidth={1} />
                <circle cx={hoverX} cy={y(hovered.peak)} r={4} fill="var(--primary)" stroke="var(--card)" strokeWidth={2} />
                <circle
                  cx={hoverX}
                  cy={y(hovered.avg)}
                  r={4}
                  fill="var(--muted-foreground)"
                  stroke="var(--card)"
                  strokeWidth={2}
                />
              </g>
            )}
            {/* Hit target: the whole plot. */}
            <rect
              x={PAD.left}
              y={PAD.top}
              width={plotW}
              height={plotH}
              fill="transparent"
              onMouseMove={onMove}
            />
          </svg>
        )}
        {hovered && (
          <div
            className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-md border bg-popover px-2.5 py-1.5 text-xs whitespace-nowrap text-popover-foreground shadow-md"
            style={{ left: Math.min(Math.max(hoverX, 80), width - 80), top: Math.max(0, y(hovered.peak) - 8) }}
            role="status"
          >
            <div className="text-muted-foreground">{bucketLabel(hovered.t, report.bucket, true)}</div>
            <div className="font-semibold tabular-nums">Peak {hovered.peak.toLocaleString()}</div>
            <div className="tabular-nums">Average {avgText(hovered.avg)}</div>
          </div>
        )}
      </div>
    </div>
  );
}

/** The same points as a table, newest first. */
export function ConcurrencyTable({ report }: { report: ConcurrencyReport }) {
  return (
    <table className="w-full text-sm">
      <thead className="sticky top-0 bg-card">
        <tr className="text-left text-muted-foreground">
          <th className="py-1 font-medium">{report.bucket === 'hour' ? 'Hour' : 'Day'}</th>
          <th className="py-1 text-right font-medium">Peak</th>
          <th className="py-1 text-right font-medium">Average</th>
        </tr>
      </thead>
      <tbody className="divide-y">
        {[...report.points].reverse().map((p) => (
          <tr key={p.t}>
            <td className="py-1">{bucketLabel(p.t, report.bucket, true)}</td>
            <td className="py-1 text-right tabular-nums">{p.peak.toLocaleString()}</td>
            <td className="py-1 text-right tabular-nums">{avgText(p.avg)}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
