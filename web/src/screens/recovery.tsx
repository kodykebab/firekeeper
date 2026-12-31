import { useState } from "react";
import type { RecoveryHost, StackBackups } from "../gen/firekeeper/v1/backup_pb";
import { Button, Select, SelectItem } from "@carbon/react";
import { Link } from "react-router";
import { backups, change, deadline, events, ifAllowed } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section, useAction } from "../parts";
import { localTime } from "../words";
import { EventRows } from "./activity";
import { backupsPath } from "./backups";

const load = async () => {
  const [report, recent] = await Promise.all([
    backups.listBackups({ recovery: true }, deadline()),
    ifAllowed(events.list({ page: { limit: 100 } }, deadline())),
  ]);
  return { report, history: recent?.events.filter((e) => e.kind.startsWith("backup.")) };
};

export function RecoveryScreen() {
  const live = useLive(load);
  const { run, running, status } = useAction(live.refresh);
  return (
    <Screen title="Recovery" live={live}>
      <Loaded live={live}>
        {({ report: { snapshot, stacks, hosts, guide }, history }) => {
          const data = stacks.filter((s) => s.volumes.length || s.target || s.backups.length);
          return (
            <>
              {snapshot && (
                <Section title="Controller">
                  <p>
                    {snapshot.assessment} · {localTime(snapshot.newest)}
                  </p>
                  <p>Keep a copy off this host and store your recovery key separately.</p>
                  {guide && (
                    <Button kind="tertiary" size="sm" onClick={() => download(guide)}>
                      Download recovery guide
                    </Button>
                  )}
                </Section>
              )}
              {hosts.length > 0 && <LostHost hosts={hosts} stacks={stacks} />}
              <Section title="Application protection">
                <p>
                  {data.filter((s) => s.protection?.checked).length} of {data.length} stacks with data or backups have a current check. A drill starts isolated
                  copies from the latest backup without network access. It leaves the live volumes in place.
                </p>
                {status}
                <Rows
                  label="Application protection"
                  rows={stacks}
                  id={(s) => s.stack}
                  empty={
                    <>
                      No stacks yet. <Link to="/backups">Set up a backup target</Link>
                    </>
                  }
                  columns={[
                    {
                      title: "Stack",
                      cell: (s) => (
                        <>
                          <Link to={backupsPath(s.stack)}>{s.stack}</Link>
                          <p>{s.protection?.workloads.join(", ")}</p>
                        </>
                      ),
                    },
                    {
                      title: "Evidence",
                      cell: (s) => (
                        <>
                          {s.protection?.assessment || "Upgrade the controller"}
                          {s.check && <p>Last drill {localTime(s.check.at)}</p>}
                          {s.check?.error && <p>{s.check.error}</p>}
                        </>
                      ),
                    },
                    {
                      title: "Recovery points",
                      cell: (s) => (
                        <>
                          <Link to={backupsPath(s.stack)}>{s.backups.length} available</Link>
                          <p>{localTime(s.backups[0]?.at)}</p>
                        </>
                      ),
                    },
                    {
                      title: "Retention",
                      cell: (s) => (
                        <>
                          {s.target}
                          <p>{s.protection?.retention}</p>
                        </>
                      ),
                    },
                    {
                      title: "Action",
                      cell: (s) =>
                        s.protection?.canDrill ? (
                          <Button
                            size="sm"
                            kind="tertiary"
                            disabled={running}
                            aria-label={"Run drill for " + s.stack}
                            onClick={() => run("Request drill", () => change((id) => backups.checkBackup({ change: id, stack: s.stack }, deadline())))}
                          >
                            Run drill
                          </Button>
                        ) : (
                          <Link to={backupsPath(s.stack)}>Inspect</Link>
                        ),
                    },
                  ]}
                />
              </Section>
              {history && (
                <Section title="Backup and retention history">
                  <EventRows events={history} empty="No backup events in the last 100 entries." />
                </Section>
              )}
            </>
          );
        }}
      </Loaded>
    </Screen>
  );
}
function LostHost({ hosts, stacks }: { hosts: RecoveryHost[]; stacks: StackBackups[] }) {
  const [lost, choose] = useState("");
  const host = hosts.find((h) => h.node === lost);
  const destinations = hosts.filter((h) => h.ready && h.node !== lost);
  return (
    <Section title="Plan for a lost host">
      <p>
        This preview changes nothing. Isolate the lost host before recovery. Review its roles and locate surviving backups before declaring a permanent loss.
      </p>
      <Select id="lost-host" labelText="Host to review" value={lost} onChange={(e) => choose(e.target.value)}>
        <SelectItem value="" text="Choose a host" />
        {hosts.map((h) => (
          <SelectItem key={h.node} value={h.node} text={h.node} />
        ))}
      </Select>
      {host && (
        <div className="stack">
          <p>Last reported controller copy on this host: {localTime(host.snapshotAt)}</p>
          {host.roles.map((r) => (
            <p key={r}>Review: {r}</p>
          ))}
          <p>
            Verify free space and backup access on the destination. Choose a recovery point and extract into a new empty directory. Inspect the files and
            manifest before applying it.
          </p>
          <Rows
            label="Affected stacks"
            rows={stacks.filter((s) => s.node === lost)}
            id={(s) => s.stack}
            empty="No stacks assigned here."
            columns={[
              { title: "Stack", cell: (s) => s.stack },
              { title: "Latest target", cell: (s) => s.backups[0]?.target || "No known point" },
              {
                title: "Extract a copy",
                cell: (s) =>
                  !s.backups.length
                    ? "Find an independent copy"
                    : destinations.length
                      ? destinations.map((h) => (
                          <p key={h.node}>
                            <Link to={backupsPath(s.stack) + "?extract=" + encodeURIComponent(h.node)}>Choose a point for {h.node}</Link>
                          </p>
                        ))
                      : "No other ready hosts",
              },
            ]}
          />
        </div>
      )}
    </Section>
  );
}
function download(guide: string) {
  const url = URL.createObjectURL(new Blob([guide], { type: "text/plain" }));
  Object.assign(document.createElement("a"), { href: url, download: "firekeeper-recovery.txt" }).click();
  setTimeout(() => URL.revokeObjectURL(url), 60000);
}
