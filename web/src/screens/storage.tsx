import { Link } from "react-router";
import { deadline, metrics } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import type { NodeStorage } from "../gen/firekeeper/v1/node_pb";
import { bytes, localTime } from "../words";

export function StorageScreen() {
  const live = useLive(() => metrics.listStorage({}, deadline()));
  return (
    <Screen title="Storage" live={live}>
      <Loaded live={live}>
        {({ nodes }) => (
          <>
            {!nodes.length && <p>No visible nodes.</p>}
            {nodes.map((node) => (
              <Section key={node.node} title={node.node} action={<Link to={`/nodes/${node.node}?tab=metrics`}>View history</Link>}>
                <p>Volume directory · {node.volumeDirectory || "None configured"}</p>
                {!node.fresh ? (
                  <p>No current inventory. Check the node connection.</p>
                ) : (
                  <>
                    <Rows
                      label="Filesystems"
                      rows={node.mounts}
                      id={(m) => m.source}
                      empty="No local filesystems reported."
                      columns={[
                        {
                          title: "Mount",
                          cell: (m) => (
                            <>
                              {m.directory} {m.readOnly && " (read-only)"}
                            </>
                          ),
                        },
                        { title: "Source", cell: (m) => m.source + " · " + m.filesystem },
                        { title: "Free / total", cell: (m) => (m.totalBytes > 0 ? `${bytes(m.freeBytes)} / ${bytes(m.totalBytes)}` : "Unknown") },
                        {
                          title: "Growth per day",
                          cell: (m) => growth(m.growthBytesPerDay),
                        },
                        { title: "Full in", cell: (m) => (m.daysLeft === undefined ? "No forecast" : `About ${m.daysLeft} days`) },
                      ]}
                    />
                    <Rows
                      label="Disks"
                      rows={node.devices}
                      id={(d) => d.name}
                      empty="No disk details reported."
                      columns={[
                        { title: "Disk", cell: (d) => d.name },
                        { title: "Medium", cell: (d) => d.medium || "Unknown" },
                        { title: "Device state", cell: (d) => d.state || "Unknown" },
                        { title: "Capacity", cell: (d) => (d.capacityBytes > 0 ? bytes(d.capacityBytes) : "Unknown") },
                      ]}
                    />
                  </>
                )}
                {!!node.locations.length && (
                  <Rows
                    label="Storage locations"
                    rows={node.locations}
                    id={(r) => r.name}
                    empty=""
                    columns={[
                      { title: "Location", cell: (r) => r.name },
                      { title: "Class", cell: (r) => r.storageClass || "Unknown" },
                      { title: "Directory", cell: (r) => r.directory },
                      {
                        title: "Free on mount",
                        cell: (r) => {
                          const m = node.mounts.find((m) => m.directory === r.mount);
                          if (!node.fresh || !m?.totalBytes) return "Unknown";
                          if (m.readOnly) return "Read-only";
                          return (
                            <>
                              {bytes(m.freeBytes)} on {m.directory}
                              {m.daysLeft !== undefined && m.daysLeft <= 7n && <p>Consider a location on another disk.</p>}
                            </>
                          );
                        },
                      },
                    ]}
                  />
                )}
                <VolumeUsage node={node} />
              </Section>
            ))}
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function growth(value?: bigint) {
  return value === undefined ? "Unknown" : value < 0n ? "−" + bytes(-value) : bytes(value);
}

function VolumeUsage({ node }: { node: NodeStorage }) {
  if (!node.volumes.length && !node.truncatedDirectories) return null;
  return (
    <>
      {node.truncatedDirectories && <p>Only the first 128 managed directories have usage readings.</p>}
      {!!node.totals.length && (
        <>
          <Rows
            label="Usage by stack and app"
            rows={node.totals}
            id={(r) => r.stack + "/" + r.workload}
            empty=""
            columns={[
              { title: "Stack", cell: (r) => <Link to={`/stacks/${r.stack}`}>{r.stack}</Link> },
              { title: "App", cell: (r) => r.workload || "All apps" },
              {
                title: "Allocated",
                cell: (r) => (r.incomplete ? (r.allocatedBytes > 0 ? "At least " + bytes(r.allocatedBytes) : "Unknown") : bytes(r.allocatedBytes)),
              },
            ]}
          />
          <p>Each app includes the volumes it shares. The stack counts each volume once.</p>
        </>
      )}
      <Rows
        label="Volumes"
        rows={node.volumes}
        id={(v) => v.stack + "/" + v.volume + "/" + v.directory}
        empty="No volume records."
        columns={[
          {
            title: "Volume",
            cell: (v) => (
              <>
                {v.stack}/{v.volume}
                <br />
                {v.directory}
              </>
            ),
          },
          { title: "Origin", cell: (v) => v.origin },
          {
            title: "Allocated",
            cell: (v) =>
              v.allocatedBytes === undefined ? (
                "Unknown"
              ) : (
                <>
                  {bytes(v.allocatedBytes)}
                  <br />
                  {localTime(v.measuredAt)}
                </>
              ),
          },
          { title: "Growth per day", cell: (v) => growth(v.growthBytesPerDay) },
          {
            title: "Protection",
            cell: (v) =>
              v.retained ? (
                "Check before reuse"
              ) : (
                <>
                  <Link to={`/backups/${v.stack}`}>
                    {v.target ? v.target + " · " : ""}
                    {v.protection}
                  </Link>
                  {v.sameHost && <p>Backup shares this {v.sameFilesystem ? "filesystem" : "host"}. Choose another host.</p>}
                </>
              ),
          },
        ]}
      />
    </>
  );
}
