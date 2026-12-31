import { Select, SelectItem, TextInput, Button } from "@carbon/react";
import { useState } from "react";
import type { NodeResources } from "../gen/firekeeper/v1/node_pb";
import { Link, useSearchParams } from "react-router";

import { deadline, metrics, change, clusterAdmin } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section, useAction } from "../parts";
import { bytes } from "../words";
import { Rebalance } from "../rebalance";
import { wakeTestText } from "../hostsleep";
import { Panels } from "../panels";
import { Suggestions } from "./overview";

export function ResourcesScreen() {
  const [params] = useSearchParams();
  const stack = params.get("stack") ?? "";
  const includePower = params.get("tab") === "power";
  const live = useLive(
    async () => {
      const [resources, insights, admin] = await Promise.all([
        metrics.listResources({ stack, includePower }, deadline()),
        metrics.listInsights({ explain: true }, deadline()),
        clusterAdmin(),
      ]);
      return { admin, strategy: resources.strategy, nodes: resources.nodes, history: insights.history, insights: insights.insights };
    },
    stack + ":" + includePower,
  );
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
            <Panels
              label="Resources"
              panels={[
                {
                  title: "Overview",
                  content: (
                    <>
                      <Section title="Node capacity" action={<Link to="/idle">Idle workloads</Link>}>
                        <p>Used memory comes from the host. Available memory subtracts workload limits and the host reserve from capacity.</p>
                        <Rows
                          label="Node capacity"
                          rows={nodes}
                          id={(r) => r.node}
                          empty="No visible nodes."
                          columns={[
                            { title: "Node", cell: (r) => <Link to={`/nodes/${r.node}`}>{r.node}</Link> },
                            { title: "State", cell: (r) => (r.sleeping ? "Asleep" : r.online ? "Online" : "Offline") },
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
                      <Section title="Usage history">
                        <p>
                          Hourly readings since the last change, up to seven days. P95 covers 95% of recorded hours. Projections extend the last daily change by
                          one day.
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
                  ),
                },
                {
                  title: "Suggestions",
                  content:
                    insights.length > 0 ? (
                      <Suggestions insights={insights} admin={admin} />
                    ) : (
                      <Section title="Suggestions">
                        <p>No current suggestions. Review usage history on Overview.</p>
                      </Section>
                    ),
                },
                {
                  title: "Placement",
                  content: (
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
                  ),
                },
                ...(admin
                  ? [
                      {
                        title: "Rebalance",
                        content: <Rebalance key={params.get("strategy")??strategy} strategy={params.get("strategy")==="spread"?"spread":params.get("strategy") === "consolidate" ? "consolidate" : strategy} />,
                      },
                    ]
                  : []),
                { title: "Power", content: <HostPower nodes={nodes} admin={admin} /> },
              ]}
            />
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

function HostPower({ nodes, admin }: { nodes: NodeResources[]; admin: boolean }) {
  const hours = (seconds: bigint) => (Number(seconds) / 3600).toFixed(1) + " h";
  return (
    <>
      <Section title="Host sleep" action={<Link to="/idle">Idle workloads</Link>}>
        <p>Last seven days. Awake time is estimated from sampled hours. Gaps stay unknown. Recorded resumes are separate from app wakes.</p>
        <Rows
          label="Host sleep"
          rows={nodes}
          id={(r) => r.node}
          empty="No hosts available for power planning."
          columns={[
            { title: "Node", cell: (r) => <Link to={`/nodes/${r.node}`}>{r.node}</Link> },
            { title: "State", cell: (r) => r.power?.state ?? "Unknown" },
            { title: "Awake", cell: (r) => (r.power && r.power.awakeSeconds + r.power.asleepSeconds > 0n ? hours(r.power.awakeSeconds) : "Unknown") },
            { title: "Asleep", cell: (r) => (r.power && r.power.awakeSeconds + r.power.asleepSeconds > 0n ? hours(r.power.asleepSeconds) : "Unknown") },
            { title: "Resumes", cell: (r) => r.power?.resumes ?? "-" },
            { title: "Last wake test", cell: (r) => (r.power ? wakeTestText(r.power) : "-") },
          ]}
        />
      </Section>
      {nodes.map(
        ({ node, power }) =>
          power && (
            <Section key={node} title={node} action={<Link to={`/nodes/${node}`}>Host settings</Link>}>
              <p>{power.advice}</p>
              {power.blockers.length > 0 && (
                <>
                  <p>What keeps this host awake</p>
                  <ul className="reasons">
                    {power.blockers.map((reason, i) => (
                      <li key={i}>{reason}</li>
                    ))}
                  </ul>
                </>
              )}
              {power.additionalSeconds !== undefined && (
                <p>Estimated extra sleep if cleared: up to {hours(power.additionalSeconds)} a week, based on observed awake time and idle delays.</p>
              )}
              {power.recurringWakes.map((wake, i) => (
                <p key={i}>{wake}</p>
              ))}
            </Section>
          ),
      )}
      {admin && <Link to="/resources?tab=rebalance&strategy=consolidate">Preview consolidation</Link>}
    </>
  );
}
