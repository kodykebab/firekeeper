import { Button } from "@carbon/react";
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
        {({ report: { snapshot, stacks }, history }) => {
          const data = stacks.filter((s) => s.volumes.length || s.target || s.backups.length);
          return (
            <>
              {snapshot && (
                <Section title="Controller">
                  <p>
                    {snapshot.assessment} · {localTime(snapshot.newest)}
                  </p>
                  <p>Keep a copy off this host and store your recovery key separately.</p>
                </Section>
              )}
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
