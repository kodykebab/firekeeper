import { Button } from "@carbon/react";

import { ObservedState, WorkloadKind } from "../gen/firekeeper/v1/common_pb";
import type { Discovered } from "../gen/firekeeper/v1/node_pb";
import { change, deadline, discovery } from "../api";
import { Loaded, Notice, useLive, useNow } from "../live";
import { Facts, Rows, Screen, Section, useAction } from "../parts";
import { State } from "../status";
import { ageAt, bytes, localTime, word } from "../words";

const load = () => discovery.list({}, deadline());

const groupOf = (workload: Discovered) => `${workload.node} · ${workload.composeProject || workload.vagrantDirectory || "no project"}`;

export function DiscoveredScreen() {
  const live = useLive(load);
  return (
    <Screen title="Discovered" live={live}>
      <p>These workloads exist on your nodes, but Firekeeper does not manage them. It never changes them. Observe one to record its metrics and events.</p>
      <Loaded live={live}>
        {({ workloads, failedRuntimes }) => (
          <>
            {failedRuntimes.map(({ node, runtime }) => (
              <Notice
                key={`${node} ${runtime}`}
                kind="warning"
                title={`${runtime} on ${node} did not answer`}
                text="Its workloads can be missing or old in this list."
              />
            ))}
            {workloads.length === 0 && failedRuntimes.length === 0 && (
              <p className="empty">Nothing found. Every workload on your nodes belongs to a stack.</p>
            )}
            {[...Map.groupBy(workloads, groupOf)].map(([group, members]) => (
              <Section key={group} title={group}>
                <Rows
                  label={group}
                  rows={members}
                  id={(workload) => workload.id}
                  empty=""
                  columns={[
                    { title: "Name", cell: (workload) => <Details workload={workload} /> },
                    { title: "State", cell: (workload) => <DiscoveredState workload={workload} receivedAt={live.receivedAt} /> },
                    { title: "Runtime", cell: (workload) => workload.runtime },
                    { title: "Observed", cell: (workload) => <ObserveButton workload={workload} refresh={live.refresh} /> },
                  ]}
                />
              </Section>
            ))}
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function DiscoveredState({ workload, receivedAt }: { workload: Discovered; receivedAt: number }) {
  const now = useNow();
  const state = word(ObservedState, workload.state);
  const age = ageAt(workload.age, receivedAt, now);
  if (!workload.fresh) return <State tone="unknown" text="Unknown" detail={`was ${state.toLowerCase()} ${age}`} />;
  return <State tone={workload.state === ObservedState.RUNNING ? "good" : "quiet"} text={state} detail={`seen ${age}`} />;
}

function Details({ workload }: { workload: Discovered }) {
  const facts: [string, string][] = [
    ["Image", workload.image],
    ["Kind", workload.kind === WorkloadKind.VM ? "VM" : "Container"],
    ["Started", localTime(workload.startedAt)],
    ["Ports", workload.ports.join(", ")],
    ["Mounts", workload.mounts.join(", ")],
    ["Networks", workload.networks.join(", ")],
    ["Restart policy", workload.restartPolicy],
    ["Memory limit", workload.memoryLimitBytes ? bytes(workload.memoryLimitBytes) : "none"],
    ["Environment names", workload.environmentNames.join(", ")],
  ];
  return (
    <details>
      <summary>{workload.name}</summary>
      <Facts narrow facts={facts} />
    </details>
  );
}

function ObserveButton({ workload, refresh }: { workload: Discovered; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  const name = workload.observed ? "Stop observing" : "Observe";
  const call = workload.observed ? discovery.unobserve : discovery.observe;
  return (
    <>
      <Button
        size="sm"
        kind="ghost"
        disabled={running}
        aria-label={`${name} ${workload.name}`}
        onClick={() => run(name, () => change<unknown>((id) => call({ change: id, id: workload.id }, deadline())))}
      >
        {name}
      </Button>
      {status}
    </>
  );
}
