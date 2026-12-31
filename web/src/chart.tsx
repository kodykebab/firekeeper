import { type KeyboardEvent, type PointerEvent, useId, useState } from "react";

import type { Point, Series } from "./gen/firekeeper/v1/node_pb";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { bytes } from "./words";

const width = 1000;
const height = 160;

interface Line {
  name: string;
  series: Series;
}

interface ChartProps {
  title: string;
  lines: Line[];
  /** The top of the scale, when the metric has a natural one. */
  maximum?: number;
}

/** Draws at most two lines on one scale. A missing value leaves a gap and never becomes zero. */
export function Chart({ title, lines, maximum }: ChartProps) {
  const [at, setAt] = useState<number>();
  const label = useId();
  const points = lines[0].series.points;
  const unit = lines[0].series.unit;
  const values = lines.flatMap((line) => line.series.points.map((point) => point.value ?? 0));
  const top = maximum ?? niceTop(Math.max(...values), unit);
  const last = points.length - 1;
  const move = (event: PointerEvent<SVGSVGElement>) => {
    const box = event.currentTarget.getBoundingClientRect();
    setAt(clamp(Math.round(((event.clientX - box.left) / box.width) * last), last));
  };
  const step = (event: KeyboardEvent) => {
    const by = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!by) return;
    event.preventDefault();
    setAt(clamp((at ?? last) + by, last));
  };
  const shown = at === undefined || at > last ? undefined : at;
  return (
    <figure className="chart">
      <figcaption id={label}>
        <h3>{title}</h3>
        {lines.length > 1 && (
          <ul className="legend">
            {lines.map((line, index) => (
              <li key={line.name} className={`legend__item legend__item--${index}`}>
                {line.name}
              </li>
            ))}
          </ul>
        )}
      </figcaption>
      <p className="chart__reading" aria-live="polite">
        {shown === undefined ? `Now ${reading(lines, last)}` : `${time(points[shown])} ${reading(lines, shown)}`}
      </p>
      <div className="chart__plot">
        <span className="chart__top">{amount(top, unit)}</span>
        <svg
          viewBox={`0 0 ${width} ${height}`}
          preserveAspectRatio="none"
          role="application"
          aria-roledescription="chart"
          aria-labelledby={label}
          tabIndex={0}
          onPointerMove={move}
          onPointerLeave={() => setAt(undefined)}
          onKeyDown={step}
          onBlur={() => setAt(undefined)}
        >
          {[0, 0.5, 1].map((part) => (
            <line key={part} className="chart__grid" x1={0} x2={width} y1={height * part} y2={height * part} />
          ))}
          {lines.map((line, index) => (
            <path key={line.name} className={`chart__line chart__line--${index}`} d={path(line.series.points, top)} />
          ))}
          {shown !== undefined && <line className="chart__cursor" x1={x(shown, last)} x2={x(shown, last)} y1={0} y2={height} />}
        </svg>
      </div>
      <div className="chart__ends">
        <span>{time(points[0])}</span>
        <span>{time(points[last])}</span>
      </div>
      <Comparison lines={lines} />
      <PointTable title={title} lines={lines} />
    </figure>
  );
}

function Comparison({ lines }: { lines: Line[] }) {
  const size = Math.floor(lines[0].series.points.length / 2);
  if (size < 2) return null;
  return (
    <details>
      <summary>Compare earlier and later samples</summary>
      <p>Mean of the first and last {size} intervals. Missing readings stay out of the mean.</p>
      {lines.map(({ name, series }) => {
        const mean = (points: Point[]) => {
          const values = points.flatMap((p) => (p.value === undefined ? [] : [p.value]));
          return values.length
            ? amount(values.reduce((a, b) => a + b, 0) / values.length, series.unit) + " (" + values.length + "/" + size + ")"
            : "no samples";
        };
        return (
          <p key={name}>
            {name} · Earlier {mean(series.points.slice(0, size))} · Later {mean(series.points.slice(-size))}
          </p>
        );
      })}
    </details>
  );
}

/** The same values as text, for a person who cannot read the chart. */
function PointTable({ title, lines }: { title: string; lines: Line[] }) {
  const [open, setOpen] = useState(false);
  const points = lines[0].series.points;
  const every = Math.ceil(points.length / 60);
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>Show as table</summary>
      {open && (
        <div className="chart__table" tabIndex={0} role="region" aria-label={`${title}, values`}>
          <table>
            <thead>
              <tr>
                <th scope="col">Time</th>
                {lines.map((line) => (
                  <th key={line.name} scope="col">
                    {line.name}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {points.map(
                (point, index) =>
                  index % every === 0 && (
                    <tr key={index}>
                      <td>{time(point)}</td>
                      {lines.map((line) => (
                        <td key={line.name}>{valueText(line.series, index)}</td>
                      ))}
                    </tr>
                  ),
              )}
            </tbody>
          </table>
        </div>
      )}
    </details>
  );
}

export const gapNames: Record<string, string> = {
  ASLEEP: "asleep",
  OFFLINE: "no contact",
  NOT_RECORDED: "not recorded",
  NOT_SUPPORTED: "not supported",
  NOT_RUNNING: "not running",
  NEW_BASELINE: "counter started again",
  READ_FAILED: "could not be read",
};

const x = (index: number, last: number) => (last > 0 ? (index / last) * width : width);

const clamp = (index: number, last: number) => Math.max(0, Math.min(last, index));

function path(points: Point[], top: number): string {
  let drawing = false;
  let result = "";
  points.forEach((point, index) => {
    if (point.value === undefined) {
      drawing = false;
      return;
    }
    const place = `${x(index, points.length - 1).toFixed(1)} ${(height - Math.min(1, point.value / top) * height).toFixed(1)}`;
    // A value between two gaps is a line without length, which the round cap shows as a dot.
    result += drawing ? `L${place}` : `M${place}L${place}`;
    drawing = true;
  });
  return result;
}

function reading(lines: Line[], index: number): string {
  if (lines.length === 1) return valueText(lines[0].series, index);
  return lines.map((line) => `${line.name.toLowerCase()} ${valueText(line.series, index)}`).join(", ");
}

function valueText(series: Series, index: number): string {
  const point = series.points[index];
  if (!point) return "no sample";
  if (point.value === undefined) return gapNames[point.gapReason] ?? point.gapReason;
  return amount(point.value, series.unit);
}

function amount(value: number, unit: string): string {
  switch (unit) {
    case "percent":
      return `${value < 10 ? value.toFixed(1) : Math.round(value)}%`;
    case "bytes":
      return bytes(value);
    case "bytes/s":
      return value < 2 ** 20 ? `${(value / 1024).toFixed(value < 10_240 ? 1 : 0)} KiB/s` : `${(value / 2 ** 20).toFixed(1)} MiB/s`;
  }
  return `${value} ${unit}`;
}

function niceTop(highest: number, unit: string): number {
  if (unit === "percent") return Math.max(10, Math.ceil(highest / 10) * 10);
  return 2 ** Math.ceil(Math.log2(Math.max(highest, 1024)));
}

function time(point: Point | undefined): string {
  if (!point?.time) return "";
  return timestampDate(point.time).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}
