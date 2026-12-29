import { Link } from "react-router";

import { Connectivity, Summary, type Workload } from "../gen/firekeeper/v1/common_pb";
import type { Insight, Node } from "../gen/firekeeper/v1/node_pb";
import type { StackBackups } from "../gen/firekeeper/v1/backup_pb";
import { backups, deadline, metrics, nodes, stacks } from "../api";
import { Loaded, Text, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { BackupState, failedCheck, NodeState, State, WorkloadState } from "../status";
import { backupsPath } from "./backups";
import { StackHealth } from "./stacks";
import { workloadPath } from "./workload";

const load = async () => {
  const [nodeList, stackList, backupList, insightList] = await Promise.all([
    nodes.list({}, deadline()),
    stacks.list({}, deadline()),
    backups.listBackups({}, deadline()),
    metrics.listInsights({}, deadline()),
  ]);
  return { nodes: nodeList.nodes, stacks: stackList.stacks, backups: backupList.stacks, insights: insightList.insights };
};

const troubled = [Summary.BLOCKED, Summary.UNHEALTHY, Summary.FAILED];

function nodeProblem(node: Node): string {
  if (!node.approved) return "Compare the fingerprint, then approve the node.";
  if (node.reasons.includes("RECOVERY_HOLD")) return "Choose which version to keep.";
  if (node.connectivity === Connectivity.ONLINE && !node.ready) return "The node accepts no work until this is solved.";
  return "";
}

export function OverviewScreen() {
  const live = useLive(load);
  return (
    <Screen title="Overview" live={live}>
      <Loaded live={live}>
        {(data) => {
          const workloads = data.stacks.flatMap((stack) => stack.workloads);
          return (
            <>
              <Problems nodes={data.nodes} workloads={workloads} backups={data.backups} receivedAt={live.receivedAt} />
              <Section title="Nodes">
                <Rows
                  label="Nodes"
                  rows={data.nodes}
                  id={(node) => node.id}
                  empty={<>No nodes yet. <Link to="/nodes">Invite the first one.</Link></>}
                  columns={[
                    { title: "Name", cell: (node) => <Link to={`/nodes/${node.name}`}>{node.name}</Link> },
                    { title: "State", cell: (node) => <NodeState node={node} receivedAt={live.receivedAt} /> },
                    { title: "Workloads", cell: (node) => workloads.filter((workload) => workload.node === node.name).length },
                  ]}
                />
              </Section>
              <Section title="Stacks">
                <Rows
                  label="Stacks"
                  rows={data.stacks}
                  id={(stack) => stack.name}
                  empty={<>No stacks yet. <Link to="/apply">Apply a manifest.</Link></>}
                  columns={[
                    { title: "Name", cell: (stack) => <Link to={`/stacks/${stack.name}`}>{stack.name}</Link> },
                    { title: "State", cell: (stack) => <StackHealth stack={stack} /> },
                    { title: "Node", cell: (stack) => stack.node },
                  ]}
                />
              </Section>
              {data.insights.length > 0 && <Suggestions insights={data.insights} />}
            </>
          );
        }}
      </Loaded>
    </Screen>
  );
}

function Suggestions({ insights }: { insights: Insight[] }) {
  return (
    <Section title="Suggestions">
      <Rows
        label="Suggestions"
        rows={insights}
        id={(insight) => `${insight.node}-${insight.workloadId}-${insight.kind}-${insight.text}`}
        empty=""
        columns={[
          {
            title: "For",
            cell: ({ node, stack, workload, workloadId }) =>
              workloadId ? (
                <Link to={workloadPath({ id: workloadId })}>{`${stack}/${workload}`}</Link>
              ) : stack ? (
                <Link to={`/stacks/${stack}`}>{stack}</Link>
              ) : (
                <Link to={`/nodes/${node}`}>{node}</Link>
              ),
          },
          { title: "Why", cell: (insight) => insight.text },
          { title: "Change", cell: (insight) => (insight.change ? <code>{insight.change}</code> : "-") },
        ]}
      />
    </Section>
  );
}

function Problems({ nodes, workloads, backups, receivedAt }: { nodes: Node[]; workloads: Workload[]; backups: StackBackups[]; receivedAt: number }) {
  const badBackups = backups.filter((stack) => stack.error || failedCheck(stack));
  const badNodes = nodes.filter(nodeProblem);
  const badWorkloads = workloads.filter((workload) => troubled.includes(workload.summary) || workload.secretChanged || workload.warning);
  return (
    <Section title="Needs action">
      {badNodes.length + badWorkloads.length + badBackups.length === 0 ? (
        <State tone="good" text="Nothing needs you" />
      ) : (
        <ul className="problems">
          {badNodes.map((node) => (
            <li key={node.id}>
              <Link to={`/nodes/${node.name}`}>{node.name}</Link>
              <NodeState node={node} receivedAt={receivedAt} />
              <p>{nodeProblem(node)}</p>
            </li>
          ))}
          {badBackups.map((stack) => (
            <li key={`backups-${stack.stack}`}>
              <Link to={backupsPath(stack.stack)}>Backups of {stack.stack}</Link>
              <BackupState stack={stack} />
              <p>
                <Text text={stack.error || (stack.check?.error ?? "")} />
              </p>
            </li>
          ))}
          {badWorkloads.map((workload) => (
            <li key={workload.id}>
              <Link to={workloadPath(workload)}>
                {workload.stack}/{workload.name}
              </Link>
              <WorkloadState workload={workload} receivedAt={receivedAt} />
              {(troubled.includes(workload.summary) || workload.secretChanged) && (
                <p>
                  <Text text={workload.advice || (workload.secretChanged ? "Restart it to use the new secret." : "Read its logs.")} />
                </p>
              )}
              {workload.warning && (
                <p>
                  <Text text={workload.warning} />
                </p>
              )}
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}
