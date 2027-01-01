import { Button } from "@carbon/react";
import { Link } from "react-router";

import { ObservedState, WorkloadKind } from "../gen/firekeeper/v1/common_pb";
import type { Discovered } from "../gen/firekeeper/v1/node_pb";
import { change, deadline, discovery } from "../api";
import { Loaded, Notice, useLive, useNow } from "../live";
import { Facts, Rows, Screen, Section, useAction } from "../parts";
import { State } from "../status";
import { ageAt, bytes, localTime, sentence, word } from "../words";

import "./discovered.scss";

const load = () => discovery.list({}, deadline());

const groupOf = ({ node, runtime, composeProject, vagrantDirectory }: Discovered) => JSON.stringify([node, runtime, composeProject, vagrantDirectory]);

export function DiscoveredScreen() {
  const live = useLive(load);
  return (
    <Screen title="Discovered" live={live}>
      <div className="stack">
        <p>Observe a workload to record metrics and events, or review a project to manage its containers in place.</p>
        <details>
          <summary>What changes when I manage a container?</summary>
          <p>Firekeeper takes over starts, stops and restarts. No data copy or downtime is planned. If you choose one container, the others stay unmanaged.</p>
          <p>Check jobs and app health before continuing. Before conversion you can give a container back with <code>fk rm STACK/WORKLOAD</code>. Convert separately for backups and updates.</p>
        </details>
      </div>
      <Loaded live={live}>
        {({ workloads, failedRuntimes }) => (
          <div className="discovery">
            {failedRuntimes.map(({ node, runtime }) => (
              <Notice
                key={`${node} ${runtime}`}
                kind="warning"
                title={`${runtime} on ${node} did not answer.`}
                text="Its workloads can be missing or old in this list."
              />
            ))}
            {workloads.length === 0 && failedRuntimes.length === 0 && (
              <p className="empty">Nothing found. Check that the nodes are connected and their runtimes are accessible.</p>
            )}
            {[...Map.groupBy(workloads, groupOf)].map(([group, members]) => (
              <InventoryGroup key={group} members={members} receivedAt={live.receivedAt} refresh={live.error ? undefined : live.refresh} />
            ))}
          </div>
        )}
      </Loaded>
    </Screen>
  );
}

function manageAddress(members: Discovered[], version: string) {
  const params = new URLSearchParams(members.map(({ id }) => ["adopt", id]));
  params.set("review", version);
  return `/apply?${params}`;
}

function InventoryGroup({ members, receivedAt, refresh }: { members: Discovered[]; receivedAt: number; refresh?: () => void }) {
  const { node, runtime, composeProject, vagrantDirectory, projectProblem, projectVersion, canAdminister } = members[0];
  const title = [composeProject || vagrantDirectory, node, runtime].filter(Boolean).join(" · ");
  const review = refresh && composeProject && projectVersion && members.every((item) => item.fresh && item.canAdminister && item.projectVersion === projectVersion);
  return (
    <Section
      title={title}
      action={review && <Link to={manageAddress(members, projectVersion)} aria-label={`Review project ${composeProject}`}>Review project</Link>}
    >
      {!canAdminister && <p>Read only. A node administrator can observe and manage workloads.</p>}
      {projectProblem && <State tone="warning" text="Project unavailable" detail={projectProblem} />}
      <Rows
        label={title}
        rows={members}
        id={(workload) => workload.id}
        empty=""
        columns={[
          { title: "Name", cell: (workload) => <Details workload={workload} /> },
          { title: "State", cell: (workload) => <DiscoveredState workload={workload} receivedAt={receivedAt} current={!!refresh && workload.fresh} /> },
          {
            title: "Management",
            cell: (workload) => {
              if (!refresh) return "Wait for a refresh";
              if (workload.takeoverProblem) return sentence(workload.takeoverProblem);
              if (!workload.fresh || !workload.takeoverVersion) return "No review available";
              if (!workload.canAdminister) return "Eligible";
              return <Link to={manageAddress([workload], workload.takeoverVersion)} aria-label={`Manage ${workload.name}`}>Manage</Link>;
            },
          },
          {
            title: "Monitoring",
            cell: (workload) => refresh && workload.canAdminister && (workload.fresh || workload.observed)
              ? <ObserveButton workload={workload} refresh={refresh} />
              : workload.observed ? "Observed" : "Off",
          },
        ]}
      />
    </Section>
  );
}

function DiscoveredState({ workload, receivedAt, current }: { workload: Discovered; receivedAt: number; current: boolean }) {
  const now = useNow();
  const state = word(ObservedState, workload.state);
  const age = ageAt(workload.age, receivedAt, now);
  if (!current) return <State tone="unknown" text="Unknown" detail={`was ${state.toLowerCase()} ${age}`} />;
  return <State tone={workload.state === ObservedState.RUNNING ? "good" : "quiet"} text={state} detail={`seen ${age}`} />;
}

function Details({ workload }: { workload: Discovered }) {
  const facts: [string, string][] = [
    ["Service", workload.composeService],
    ["Image", workload.image],
    ["Kind", workload.kind === WorkloadKind.VM ? "VM" : "Container"],
    ["Started", workload.startedAt ? localTime(workload.startedAt) : ""],
    ["Ports", workload.ports.join(", ")],
    ["Mounts", workload.mounts.join(", ")],
    ["Networks", workload.networks.join(", ")],
    ["Restart policy", workload.restartPolicy],
    ["Memory limit", workload.memoryLimitBytes ? bytes(workload.memoryLimitBytes) : workload.kind === WorkloadKind.VM ? "" : "none"],
    ["Environment names", workload.environmentNames.join(", ")],
  ];
  return (
    <>
      <details>
        <summary>{workload.name}</summary>
        <Facts narrow facts={facts} />
      </details>
      {workload.dependsOn.length > 0 && <span className="state__detail">Depends on {workload.dependsOn.join(", ")}</span>}
    </>
  );
}

function ObserveButton({ workload, refresh }: { workload: Discovered; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  const name = workload.observed ? "Stop observing" : "Observe";
  const call = workload.observed ? discovery.unobserve : discovery.observe;
  return (
    <>
      <Button
        size="md"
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
