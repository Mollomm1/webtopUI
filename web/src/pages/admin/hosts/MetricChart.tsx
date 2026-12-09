import { useState, type MouseEvent } from 'react';
import { niceStep, useWidth } from '../dashboard/LaunchesChart';

const HEIGHT = 160;
const PAD = { top: 10, right: 10, bottom: 22, left: 40 };

export interface MetricPoint {
  t: string;
  v: number;
  /** Extra line in the tooltip, e.g. "3.2 GB / 8 GB". */
  detail?: string;
}

const timeFormat = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit' });
const dayTimeFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
const dayFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' });

/**
 * One series over time (solid line over a light area) with a crosshair
 * tooltip, in the style of the reports' concurrency chart.
 */
export function MetricChart({
  points,
  label,
  format,
  max,
  spanHours,
  testId,
}: {
  points: MetricPoint[];
  /** Accessible name, e.g. "CPU usage". */
  label: string;
  format: (v: number) => string;
  /** Fixed top of the axis (e.g. 100 for percentages); otherwise from the data. */
  max?: number;
  /** Hours the chart covers, to pick the axis labels. */
  spanHours: number;
  testId?: string;
}) {
  const [ref, width] = useWidth<HTMLDivElement>();
  const [hover, setHover] = useState<number | null>(null);

  const peak = Math.max(0, ...points.map((p) => p.v));
  let top: number;
  let ticks: number[];
  if (max !== undefined) {
    top = max;
    ticks = [0, max / 4, max / 2, (3 * max) / 4, max];
  } else {
    const step = niceStep(peak);
    top = Math.max(step, Math.ceil(peak / step) * step);
    ticks = Array.from({ length: Math.floor(top / step) + 1 }, (_, i) => i * step);
  }

  const times = points.map((p) => new Date(p.t).getTime());
  const t0 = times.length ? Math.min(...times) : 0;
  const t1 = times.length ? Math.max(...times) : 1;
  const plotW = Math.max(0, width - PAD.left - PAD.right);
  const plotH = HEIGHT - PAD.top - PAD.bottom;
  const x = (i: number) => PAD.left + (t1 === t0 ? plotW / 2 : ((times[i] - t0) / (t1 - t0)) * plotW);
  const y = (v: number) => PAD.top + plotH - (Math.min(v, top) / top) * plotH;

  const line = points.map((p, i) => `${i === 0 ? 'M' : 'L'}${x(i).toFixed(1)},${y(p.v).toFixed(1)}`).join('');
  const area = points.length > 0 ? `${line}L${x(points.length - 1).toFixed(1)},${y(0)}L${x(0).toFixed(1)},${y(0)}Z` : '';

  const labelCount = Math.max(2, Math.floor(plotW / 80));
  const fmt = spanHours > 24 ? dayFormat : timeFormat;
  const axisLabels =
    times.length > 1 ? Array.from({ length: labelCount }, (_, i) => t0 + ((t1 - t0) * i) / (labelCount - 1)) : [];

  const onMove = (e: MouseEvent<SVGRectElement>) => {
    if (points.length === 0 || plotW <= 0) return;
    const box = e.currentTarget.getBoundingClientRect();
    const at = t0 + ((e.clientX - box.left) / box.width) * (t1 - t0);
    let best = 0;
    for (let i = 1; i < times.length; i++) if (Math.abs(times[i] - at) < Math.abs(times[best] - at)) best = i;
    setHover(best);
  };

  const hovered = hover !== null ? points[hover] : undefined;
  const hoverX = hover !== null ? x(hover) : 0;

  return (
    <div ref={ref} className="relative w-full" onMouseLeave={() => setHover(null)} data-testid={testId}>
      {width > 0 && (
        <svg
          width={width}
          height={HEIGHT}
          role="img"
          aria-label={`${label}, ${points.length} samples, peak ${format(peak)}`}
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
              <text x={PAD.left - 6} y={y(t)} dy="0.32em" textAnchor="end" fontSize={10} fill="currentColor">
                {format(t)}
              </text>
            </g>
          ))}
          {axisLabels.map((t, i) => (
            <text
              key={t}
              x={PAD.left + (plotW * i) / (axisLabels.length - 1)}
              y={HEIGHT - 5}
              textAnchor={i === 0 ? 'start' : i === axisLabels.length - 1 ? 'end' : 'middle'}
              fontSize={10}
              fill="currentColor"
            >
              {fmt.format(new Date(t))}
            </text>
          ))}
          <path d={area} fill="var(--primary)" opacity={0.12} />
          <path d={line} fill="none" stroke="var(--primary)" strokeWidth={1.75} strokeLinejoin="round" />
          {hovered && (
            <g pointerEvents="none">
              <line x1={hoverX} x2={hoverX} y1={PAD.top} y2={PAD.top + plotH} stroke="var(--border)" strokeWidth={1} />
              <circle cx={hoverX} cy={y(hovered.v)} r={3.5} fill="var(--primary)" stroke="var(--card)" strokeWidth={2} />
            </g>
          )}
          <rect x={PAD.left} y={PAD.top} width={plotW} height={plotH} fill="transparent" onMouseMove={onMove} />
        </svg>
      )}
      {hovered && (
        <div
          className="pointer-events-none absolute z-10 -translate-x-1/2 -translate-y-full rounded-md border bg-popover px-2.5 py-1.5 text-xs whitespace-nowrap text-popover-foreground shadow-md"
          style={{ left: Math.min(Math.max(hoverX, 80), width - 80), top: Math.max(0, y(hovered.v) - 8) }}
          role="status"
        >
          <div className="text-muted-foreground">{dayTimeFormat.format(new Date(hovered.t))}</div>
          <div className="font-semibold tabular-nums">{format(hovered.v)}</div>
          {hovered.detail && <div className="tabular-nums text-muted-foreground">{hovered.detail}</div>}
        </div>
      )}
    </div>
  );
}
