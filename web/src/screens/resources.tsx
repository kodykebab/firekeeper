import { Link, useSearchParams } from "react-router";

import { deadline, metrics } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { bytes } from "../words";
import { Suggestions } from "./overview";

export function ResourcesScreen() {
  const [params] = useSearchParams();
  const stack = params.get("stack") ?? "";
  const live = useLive(async () => {
    const [resources, insights] = await Promise.all([metrics.listResources({ stack }, deadline()), metrics.listInsights({}, deadline())]);
    return { nodes: resources.nodes, insights: insights.insights };
  }, stack);
  return (
    <Screen title="Resources" live={live}>
      <Loaded live={live}>
        {({ nodes, insights }) => (
          <>
            {stack && (
              <Section title={`Placement of ${stack}`} action={<Link to="/resources">All resources</Link>}>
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
            {insights.length > 0 && <Suggestions insights={insights} />}
          </>
        )}
      </Loaded>
    </Screen>
  );
}
