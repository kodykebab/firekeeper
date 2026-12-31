import { Link } from "react-router";
import { deadline, metrics } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { bytes } from "../words";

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
                          cell: (m) =>
                            m.growthBytesPerDay === undefined
                              ? "Unknown"
                              : m.growthBytesPerDay < 0n
                                ? "−" + bytes(-m.growthBytesPerDay)
                                : bytes(m.growthBytesPerDay),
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
              </Section>
            ))}
          </>
        )}
      </Loaded>
    </Screen>
  );
}
