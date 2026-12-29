import { Link } from "react-router";

import type { Insight } from "../gen/firekeeper/v1/node_pb";
import { backups, deadline, metrics, nodes, stacks } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { Problems } from "../problems";
import { NodeState } from "../status";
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

export function OverviewScreen() {
  const live = useLive(load);
  return (
    <Screen title="Overview" live={live}>
      <Loaded live={live}>
        {(data) => {
          const workloads = data.stacks.flatMap((stack) => stack.workloads);
          return (
            <>
              <Problems nodes={data.nodes} workloads={workloads} backups={data.backups} receivedAt={live.receivedAt} old={live.error !== undefined} />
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
