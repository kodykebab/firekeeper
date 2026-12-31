import { Button, RadioButton, RadioButtonGroup } from "@carbon/react";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";

import { bonfire } from "../appearance";
import { type Difference, type Node, Winner } from "../gen/firekeeper/v1/node_pb";
import { change, clusterAdmin, deadline, events, ifAllowed, nodes, workloads } from "../api";
import { buildLimitsText, ChangeBuildLimits } from "../buildlimits";
import { HostSleepActions, hostSleepText, StaysAwake, wakeTestText } from "../hostsleep";
import { Fire } from "../bonfires";
import { Loaded, Notice, useLive } from "../live";
import { Metrics } from "../metrics";
import { Rebalance } from "../rebalance";
import { Panels } from "../panels";
import { Confirm, Facts, Rows, Screen, Section, useAction } from "../parts";
import { NodeState, WorkloadState } from "../status";
import { bytes, localTime } from "../words";
import { EventRows } from "./activity";
import { workloadPath } from "./workload";

export function NodeScreen() {
  const { name = "" } = useParams();
  const live = useLive(async () => {
    const [{ node }, list, history, admin] = await Promise.all([
      nodes.get({ id: name }, deadline()),
      workloads.list({}, deadline()),
      ifAllowed(events.list({ node: name, page: { limit: 10 } }, deadline())),
      clusterAdmin(),
    ]);
    return { node: node!, admin, workloads: list.workloads.filter((workload) => workload.node === name), events: history?.events };
  }, name);
  return (
    <Screen title={name} live={live} scene="menu">
      <Loaded live={live}>
        {({ node, workloads, events, admin }) => (
          <>
            {bonfire && <Fire node={node} />}
            <section className={bonfire ? "plate" : "section"}>
              <NodeState node={node} receivedAt={live.receivedAt} />
              {node.refusedMachine && (
                <Notice
                  kind="warning"
                  title={`Somebody used the key of this node on the Tailscale machine ${node.refusedMachine}`}
                  text="If you moved the node, approve it again. If not, remove the node, because somebody has its key."
                />
              )}
              <NodeActions node={node} stacks={[...new Set(workloads.map((workload) => workload.stack))]} refresh={live.refresh} />
            </section>
            {node.reasons.includes("RECOVERY_HOLD") && (
              <div className="board">
                <Recovery node={node} refresh={live.refresh} />
              </div>
            )}
            <Panels
              label="Parts of the node"
              panels={[
                {
                  title: "Summary",
                  content: (
                    <>
                      <section className="section">
                        <NodeFacts node={node} />
                        {node.sleep && <StaysAwake sleep={node.sleep} />}
                        <Link to="/resources?tab=power">Compare host sleep</Link>
                      </section>
                      <Section title="Workloads">
                        <Rows
                          label="Workloads"
                          rows={workloads}
                          id={(workload) => workload.id}
                          empty="No workloads on this node."
                          columns={[
                            { title: "Name", cell: (workload) => <Link to={workloadPath(workload)}>{workload.stack}/{workload.name}</Link> },
                            { title: "State", cell: (workload) => <WorkloadState workload={workload} receivedAt={live.receivedAt} /> },
                          ]}
                        />
                      </Section>
                      <Section title="Events">
                        <EventRows events={events} empty="Nothing happened to this node yet." />
                      </Section>
                    </>
                  ),
                },
                ...(admin && node.approved ? [{ title:"Maintenance",content:<Rebalance key={node.id} strategy="drain" drain={{node:node.name,stacks:[...new Set(workloads.map(w=>w.stack))]}}/> }]:[]),
                ...(node.approved ? [{ title: "Metrics", content: <Metrics node={name} /> }] : []),
              ]}
            />
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function NodeFacts({ node }: { node: Node }) {
  return (
    <Facts
      facts={[
        ["System", node.operatingSystem],
        ["Memory", node.memoryBytes ? bytes(node.memoryBytes) : ""],
        ["Builds", buildLimitsText(node)],
        ["Host sleep", node.sleep ? hostSleepText(node.sleep) : ""],
        ["Wake test", node.sleep ? wakeTestText(node.sleep) : ""],
        ["Agent", node.agentVersion],
        ["Addresses", node.addresses.join(", ")],
        ["Controller snapshot", node.snapshotAt ? localTime(node.snapshotAt) : "none"],
        ["Fingerprint", <code>{node.fingerprint}</code>],
      ]}
    />
  );
}

function NodeActions({ node, stacks, refresh }: { node: Node; stacks: string[]; refresh: () => void }) {
  const navigate = useNavigate();
  const { run, running, status } = useAction(refresh);
  const held = node.reasons.includes("MAINTENANCE");
  const hold = (hold: boolean) => run(hold ? "Hold" : "End hold", () => change((id) => nodes.setHold({ change: id, id: node.id, hold }, deadline())));
  return (
    <>
      <div className="actions actions--start">
        {(!node.approved || node.refusedMachine) && (
          <Confirm
            label="Approve"
            title={`Approve ${node.name}?`}
            confirm="They are the same"
            kind="primary"
            action={() => change((id) => nodes.approve({ change: id, id: node.id, fingerprint: node.fingerprint }, deadline()))}
            done={refresh}
          >
            <p>Compare this fingerprint with the one that the agent shows on its host.</p>
            <code className="fingerprint">{node.fingerprint}</code>
          </Confirm>
        )}
        {node.approved && (
          <Button size="md" kind="tertiary" disabled={running} onClick={() => hold(!held)}>
            {held ? "End hold" : "Hold for maintenance"}
          </Button>
        )}
        {node.approved&&!held&&<Link to="/resources?tab=rebalance&strategy=spread">Preview redistribution</Link>}
{node.approved && node.buildLimits && node.defaultBuildLimits && (
          <ChangeBuildLimits node={node} limits={node.buildLimits} defaults={node.defaultBuildLimits} refresh={refresh} />
        )}
        {node.approved && node.sleep && <HostSleepActions node={node} sleep={node.sleep} refresh={refresh} />}
        <Confirm
          label="Remove node"
          title={`Remove ${node.name}?`}
          confirm="Remove"
          danger
          kind="danger--ghost"
          action={() => change((id) => nodes.remove({ change: id, id: node.id, stacks: stacks.length }, deadline()))}
          done={() => navigate("/nodes")}
        >
          {stacks.length === 0 ? (
            <p>The node can no longer connect.</p>
          ) : (
            <>
              <p>Firekeeper also forgets its stacks: {stacks.join(", ")}. Do this only when the host is gone for good. Their backups stay, so they can start on another node.</p>
              <p>If the host starts again, it still runs them, and Firekeeper cannot stop them.</p>
            </>
          )}
        </Confirm>
      </div>
      {status}
    </>
  );
}

/** Lets a person choose between the two histories after the controller came back from a snapshot. */
function Recovery({ node, refresh }: { node: Node; refresh: () => void }) {
  const live = useLive(async () => nodes.recover({ id: node.id }, deadline()), node.id);
  const [winners, setWinners] = useState<Record<string, Winner>>({});
  return (
    <Section title="Choose what to keep">
      <p>The controller came back from a snapshot. The node knows a different history, and nothing changes on it until you choose.</p>
      <Loaded live={live}>
        {({ differences, outdatedSecrets }) => (
          <>
            {outdatedSecrets.length > 0 && (
              <Notice kind="warning" title="Set these secrets again" text={`The controller has an older value of ${outdatedSecrets.join(", ")}.`} />
            )}
            <Rows
              label="Differences"
              rows={differences}
              id={(difference) => difference.workloadId}
              empty="No differences are left."
              columns={[
                { title: "Workload", cell: (difference) => `${difference.stack}/${difference.workload}` },
                { title: "Changed", cell: (difference) => difference.fields.join(", ") || "-" },
                {
                  title: "Keep",
                  cell: (difference) => (
                    <WinnerChoice difference={difference} winner={winners[difference.workloadId]} choose={(winner) => setWinners({ ...winners, [difference.workloadId]: winner })} />
                  ),
                },
              ]}
            />
            <div className="actions actions--start">
              <Confirm
                label="Keep these versions"
                title="Keep the chosen versions?"
                confirm="Keep them"
                kind="primary"
                disabled={differences.length === 0 || differences.some((difference) => !winners[difference.workloadId])}
                action={() => change((id) => nodes.recover({ change: id, id: node.id, winners }, deadline()))}
                done={refresh}
              >
                <p>The other versions are gone after this. The node then follows the controller again.</p>
              </Confirm>
            </div>
          </>
        )}
      </Loaded>
    </Section>
  );
}

function WinnerChoice({ difference, winner, choose }: { difference: Difference; winner?: Winner; choose: (winner: Winner) => void }) {
  const version = (side: string, generation: bigint) => (generation === 0n ? `${side}: removed` : `${side}: generation ${generation}`);
  return (
    <RadioButtonGroup
      name={`keep-${difference.workloadId}`}
      legendText={`Version of ${difference.workload}`}
      orientation="vertical"
      valueSelected={winner ?? ""}
      onChange={(value) => choose(Number(value))}
    >
      <RadioButton labelText={version("Node", difference.agentGeneration)} value={Winner.AGENT} id={`${difference.workloadId}-agent`} />
      <RadioButton labelText={version("Controller", difference.controllerGeneration)} value={Winner.CONTROLLER} id={`${difference.workloadId}-controller`} />
    </RadioButtonGroup>
  );
}
