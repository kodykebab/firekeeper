import { ContentSwitcher, Switch } from "@carbon/react";
import { type Duration, durationFromMs, durationMs } from "@bufbuild/protobuf/wkt";
import { useState } from "react";
import { Link } from "react-router";

import type { IdleWorkload } from "../gen/firekeeper/v1/node_pb";
import { deadline, metrics } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { WorkloadState } from "../status";
import { workloadPath } from "./workload";

const hour = 3_600_000;

const periods = [
  { name: "day", title: "24 hours", length: 24 * hour },
  { name: "week", title: "7 days", length: 168 * hour },
  { name: "month", title: "30 days", length: 720 * hour },
];

export function IdleScreen() {
  const [period, setPeriod] = useState(periods[1]);
  const live = useLive(async () => (await metrics.listIdle({ period: durationFromMs(period.length) }, deadline())).workloads, period.name);
  return (
    <Screen title="Idle" live={live}>
      <p>These workloads sleep when nobody uses them, and wake on the next connection. Time in which the host was off or asleep does not count.</p>
      <Section
        title="Sleep"
        action={
          <ContentSwitcher size="md" selectedIndex={periods.indexOf(period)} onChange={({ index }) => setPeriod(periods[index!])} aria-label="Period">
            {periods.map(({ name, title }) => (
              <Switch key={name} name={name} text={title} />
            ))}
          </ContentSwitcher>
        }
      >
        <Loaded live={live}>
          {(list) => (
            <Rows
              label="Sleep"
              rows={list}
              id={({ workload }) => workload!.id}
              empty="No workload sleeps when it is idle. Add idle: { freeze_after: 10m } to a workload in its manifest."
              columns={[
                { title: "Name", cell: ({ workload }) => <Link to={workloadPath(workload!)}>{`${workload!.stack}/${workload!.name}`}</Link> },
                { title: "State", cell: ({ workload }) => <WorkloadState workload={workload!} receivedAt={live.receivedAt} /> },
                { title: "Asleep", cell: sleepShare },
                { title: "Wakes", cell: ({ wakes }) => String(wakes) },
                { title: "Half wake within", cell: ({ wakeP50 }) => wakeTime(wakeP50) },
                { title: "95% wake within", cell: ({ wakeP95 }) => wakeTime(wakeP95) },
              ]}
            />
          )}
        </Loaded>
      </Section>
    </Screen>
  );
}

function sleepShare({ asleep, awake }: IdleWorkload): string {
  const sleeping = asleep ? durationMs(asleep) : 0;
  const total = sleeping + (awake ? durationMs(awake) : 0);
  return total === 0 ? "-" : `${Math.round((100 * sleeping) / total)}% · ${(sleeping / hour).toFixed(1)} h`;
}

function wakeTime(took: Duration | undefined): string {
  if (!took) return "-";
  const milliseconds = durationMs(took);
  return milliseconds < 1000 ? `${Math.floor(milliseconds)} ms` : `${(milliseconds / 1000).toFixed(1)} s`;
}
