import { Select, SelectItem, TextInput, Button } from "@carbon/react";
import { useState } from "react";
import type { NodeResources } from "../gen/firekeeper/v1/node_pb";
import { Link, useSearchParams } from "react-router";

import { deadline, metrics, change, clusterAdmin } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section, useAction } from "../parts";
import { bytes } from "../words";
import { Rebalance } from "../rebalance";
import { Suggestions } from "./overview";

export function ResourcesScreen() {
  const [params] = useSearchParams();
  const stack = params.get("stack") ?? "";
  const live = useLive(async () => {
    const [resources, insights, admin] = await Promise.all([
      metrics.listResources({ stack }, deadline()),
      metrics.listInsights({ explain: true }, deadline()),
      clusterAdmin(),
    ]);
    return { admin, strategy: resources.strategy, nodes: resources.nodes, history: insights.history, insights: insights.insights };
  }, stack);
  return (
    <Screen title="Resources" live={live}>
      <Loaded live={live}>
        {({ nodes, insights, strategy, admin, history }) => (
          <>
            {stack && (
              <Section title={`Placement of ${stack}`} action={<Link to="/resources">All resources</Link>}>
              <Link to={`/stacks/${stack}`}>Review a move on the stack page</Link>
                <Rows
                  label="Placement"
                  rows={nodes}
                  id={(r) => r.node}
                  empty="No visible nodes."
                  columns={[
                    { title: "Node", cell: (r) => r.node },
                    { title: "Move eligibility", cell: (r) => r.placement },
                  ]}
                />
              </Section>
            )}
            <Section title="Node capacity" action={<Link to="/idle">Idle workloads</Link>}>
              <p>Used memory comes from the host. Available memory subtracts workload limits and the host reserve from capacity.</p>
              <Rows
                label="Node capacity"
                rows={nodes}
                id={(r) => r.node}
                empty="No visible nodes."
                columns={[
                  { title: "Node", cell: (r) => <Link to={`/nodes/${r.node}`}>{r.node}</Link> },
                  { title: "State", cell: (r) => (r.online ? "Online" : "Offline") },
                  { title: "CPU", cell: (r) => (r.cpuPercent === undefined ? "-" : Math.round(r.cpuPercent) + "%") },
                  { title: "Used", cell: (r) => (r.usedBytes === undefined ? "-" : bytes(r.usedBytes)) },
                  { title: "Capacity", cell: (r) => (r.capacityBytes ? bytes(r.capacityBytes) : "Unknown") },
                  { title: "Available", cell: (r) => (r.availableBytes === undefined ? "Unknown" : bytes(r.availableBytes)) },
                ]}
              />
            </Section>
            <Section title="Memory commitments">
              <Rows
                label="Memory commitments"
                rows={nodes}
                id={(r) => r.node}
                empty="No visible nodes."
                columns={[
                  { title: "Node", cell: (r) => r.node },
                  { title: "Host reserve", cell: (r) => bytes(r.reserveBytes) },
                  { title: "Containers", cell: (r) => bytes(r.containersBytes) },
                  { title: "VMs", cell: (r) => bytes(r.vmsBytes) },
                  { title: "Observed", cell: (r) => bytes(r.observedBytes) },
                ]}
              />
            </Section>
            <Section title="Placement">
              <p>Default strategy: {strategy}. Labels describe hardware and location. Changes affect future placement decisions.</p>
              {nodes.map((n) => (
                <p key={n.node}>
                  <strong>{n.node}</strong>{" "}
                  {Object.entries(n.labels)
                    .map(([k, v]) => k + "=" + v)
                    .join(", ") || "No labels"}
                </p>
              ))}
              {admin && <PlacementSettings key={strategy} strategy={strategy} nodes={nodes} refresh={live.refresh} />}
            </Section>
            {admin && <Rebalance key={strategy} strategy={strategy} />}
            {insights.length > 0 && <Suggestions insights={insights} admin={admin} />}
            <Section title="Usage history">
              <p>
                Hourly readings since the last change, up to seven days. P95 covers 95% of recorded hours. Projections extend the last daily change by one day.
              </p>
              <Rows
                label="Usage history"
                rows={history}
                empty="No visible services."
                id={(h) => h.workloadId}
                columns={[
                  { title: "Service", cell: (h) => <Link to={`/workloads/${h.workloadId}`}>{h.workload}</Link> },
                  { title: "Memory", cell: (h) => h.memory },
                  { title: "CPU", cell: (h) => h.cpu },
                  { title: "Pressure", cell: (h) => h.pressure },
                ]}
              />
            </Section>
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function PlacementSettings({ strategy, nodes, refresh }: { strategy: string; nodes: NodeResources[]; refresh: () => void }) {
  const [choice, setChoice] = useState(strategy);
  const [node, setNode] = useState("");
  const [label, setLabel] = useState("");
  const [key, ...values] = label.split("=");
  const action = useAction(refresh);
  return (
    <>
      <Select id="strategy" labelText="Default strategy" value={choice} onChange={(e) => setChoice(e.target.value)}>
        {["balanced", "spread", "consolidate", "performance"].map((value) => (
          <SelectItem key={value} value={value} text={value} />
        ))}
      </Select>
      <Button
        size="md"
        disabled={choice === strategy || action.running}
        onClick={() => action.run("Saving", () => change((id) => metrics.setPlacement({ change: id, strategy: choice }, deadline())))}
      >
        Save strategy
      </Button>
      {nodes.length > 0 && (
        <>
          <Select id="label-node" labelText="Node" value={node} onChange={(e) => setNode(e.target.value)}>
            <SelectItem value="" text="Choose a node" />
            {nodes.map((n) => (
              <SelectItem key={n.node} value={n.node} text={n.node} />
            ))}
          </Select>
          <TextInput
            id="node-label"
            labelText="Label"
            helperText="Use key=value to set a label or key= to remove it."
            value={label}
            onChange={(e) => setLabel(e.target.value)}
          />
          <Button
            size="md"
            disabled={action.running || !node || !key || values.length !== 1}
            onClick={() => action.run("Saving", () => change((id) => metrics.setPlacement({ change: id, node, label: key, value: values[0] }, deadline())))}
          >
            {label.endsWith("=") ? "Remove label" : "Save label"}
          </Button>
        </>
      )}
      {action.status}
    </>
  );
}
