import { ContentSwitcher, Switch } from "@carbon/react";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { useState } from "react";

import { Resolution, type Series } from "./gen/firekeeper/v1/node_pb";
import { deadline, metrics } from "./api";
import { Chart, gapNames } from "./chart";
import { Loaded, useLive } from "./live";
import { Section } from "./parts";
import { short } from "./words";
import { timestampDate } from "@bufbuild/protobuf/wkt";

const hour = 3_600_000;

const ranges = [
  { name: "hour", title: "1 hour", length: hour, resolution: Resolution.TEN_SECONDS },
  { name: "day", title: "24 hours", length: 24 * hour, resolution: Resolution.MINUTE },
  { name: "month", title: "30 days", length: 720 * hour, resolution: Resolution.HOUR },
];

interface ChartOf {
  title: string;
  lines: Record<string, string>;
}

const nodeCharts: ChartOf[] = [
  { title: "CPU", lines: { "cpu.user": "Programs", "cpu.system": "Kernel" } },
  { title: "Memory used", lines: { "memory.used": "Used" } },
  { title: "Network", lines: { "network.receive": "Receive", "network.transmit": "Send" } },
  { title: "Disk", lines: { "disk.read": "Read", "disk.write": "Write" } },
];

const workloadCharts: ChartOf[] = [
  { title: "CPU, percent of one core", lines: { "cpu.use": "CPU" } },
  { title: "Memory used", lines: { "memory.used": "Used" } },
  { title: "Network", lines: { "network.receive": "Receive", "network.transmit": "Send" } },
  { title: "Disk", lines: { "disk.read": "Read", "disk.write": "Write" } },
];

/** The metrics of a node, or of one of its workloads. */
export function Metrics({ node, workloadId = "" }: { node: string; workloadId?: string }) {
  const [range, setRange] = useState(ranges[0]);
  const charts = workloadId ? workloadCharts : nodeCharts;
  const live = useLive(async () => {
    const now = Date.now();
    const request = {
      node,
      workloadId,
      metrics: charts.flatMap((chart) => Object.keys(chart.lines)),
      from: timestampFromMs(now - range.length),
      to: timestampFromMs(now),
      resolution: range.resolution,
    };
    return (await metrics.query(request, deadline())).series;
  }, `${node} ${workloadId} ${range.name}`);
  return (
    <Section
      title="Metrics"
      action={
        <ContentSwitcher size="md" selectedIndex={ranges.indexOf(range)} onChange={({ index }) => setRange(ranges[index!])} aria-label="Time range">
          {ranges.map(({ name, title }) => (
            <Switch key={name} name={name} text={title} />
          ))}
        </ContentSwitcher>
      }
    >
      <Loaded live={live}>
        {(series) =>
          series.some((one) => one.points.length > 0) ? (
            <>
              {!workloadId && <Timeline series={series[0]} step={range.length} />}
              <div className="charts">
                {charts.map((chart) => {
                  const lines = Object.entries(chart.lines).flatMap(([metric, name]) => {
                    const found = series.find((one) => one.metric === metric);
                    return found ? [{ name, series: found }] : [];
                  });
                  return lines.length > 0 && <Chart key={chart.title} title={chart.title} lines={lines} />;
                })}
              </div>
            </>
          ) : (
            <p className="empty">No samples yet. The first ones arrive within a minute.</p>
          )
        }
      </Loaded>
    </Section>
  );
}

/** Shows when the host was awake. The reasons of the gaps in its metrics say so. */
function Timeline({ series, step }: { series: Series; step: number }) {
  const periods: { state: string; count: number; from: number }[] = [];
  for (const point of series.points) {
    const state = ["ASLEEP", "OFFLINE", "NOT_RECORDED"].includes(point.gapReason) ? point.gapReason : "AWAKE";
    const last = periods.at(-1);
    if (last?.state === state) last.count++;
    else periods.push({ state, count: 1, from: point.time ? timestampDate(point.time).getTime() : 0 });
  }
  const total = series.points.length;
  const name = (state: string) => (state === "AWAKE" ? "Awake" : gapNames[state].replace(/^./, (first) => first.toUpperCase()));
  const states = [...new Set(periods.map((period) => period.state))];
  const share = (state: string) =>
    (periods.filter((period) => period.state === state).reduce((sum, period) => sum + period.count, 0) / total) * step;
  return (
    <figure className="timeline">
      <figcaption>
        <h3>Awake and asleep</h3>
        <ul className="legend">
          {states.map((state) => (
            <li key={state} className={`legend__item legend__item--${state.toLowerCase()}`}>
              {name(state)} {short(share(state))}
            </li>
          ))}
        </ul>
      </figcaption>
      <div className="timeline__bar" aria-hidden="true">
        {periods.map((period) => (
          <span
            key={period.from}
            className={`timeline__part timeline__part--${period.state.toLowerCase()}`}
            style={{ flexGrow: period.count }}
            title={`${name(period.state)} from ${new Date(period.from).toLocaleString()}, ${short((period.count / total) * step)}`}
          />
        ))}
      </div>
    </figure>
  );
}
