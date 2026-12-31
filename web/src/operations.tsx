import { InProgress, Notification } from "@carbon/icons-react";
import { Button, Checkbox, Select, SelectItem } from "@carbon/react";
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { Link } from "react-router";
import { deadline, events, identities, ifAllowed, jobs } from "./api";
import { type Event } from "./gen/firekeeper/v1/workload_pb";
import { Loaded, Notice, useLive } from "./live";
import { Rows, Screen, Section } from "./parts";
import { localTime } from "./words";
import { EventMessage } from "./screens/activity";

const page = { limit: 100 };
const load = async () => {
  const [recent, unfinished, identity] = await Promise.all([
    ifAllowed(events.list({ page }, deadline())),
    ifAllowed(jobs.list({ page, unfinishedOnly: true }, deadline())),
    identities.whoAmI({}, deadline()),
  ]);
  return {
    events: recent?.events,
    jobs: unfinished?.jobs,
    key: identity.authorityId && identity.device?.id ? "firekeeper-read:" + identity.authorityId + ":" + identity.device.id : "",
  };
};

// A controller restore may reuse an event number.
const marker = (e: Event) => [e.id, e.time?.seconds, e.time?.nanos].join("/");
function useOperations() {
  const live = useLive(load);
  const [read, setRead] = useState(new Set<string>());
  const [temporary, warn] = useState(false);
  const key = live.data?.key;
  useEffect(() => {
    if (!key) {
      setRead(new Set());
      return;
    }
    function restore() {
      try {
        const ids = JSON.parse(localStorage.getItem(key!) ?? "[]");
        setRead(new Set(Array.isArray(ids) ? ids.slice(0, page.limit) : []));
      } catch {
        warn(true);
      }
    }
    restore();
    const update = (e: StorageEvent) => {
      if (e.key === key) restore();
    };
    window.addEventListener("storage", update);
    return () => window.removeEventListener("storage", update);
  }, [key]);
  function mark(entries: Event[], seen: boolean) {
    const next = new Set(read);
    for (const e of entries)
      if (seen) next.add(marker(e));
      else next.delete(marker(e));
    const keep = (live.data?.events ?? []).map(marker).filter((id) => next.has(id));
    setRead(new Set(keep));
    if (!key) {
      warn(true);
      return;
    }
    try {
      localStorage.setItem(key, JSON.stringify(keep));
    } catch {
      warn(true);
    }
  }
  return { live, read, mark, temporary };
}
const Operations = createContext<ReturnType<typeof useOperations> | null>(null);

export function OperationFeed({ children }: { children: ReactNode }) {
  const operations = useOperations();
  return <Operations.Provider value={operations}>{children}</Operations.Provider>;
}

export function OperationLinks() {
  const { live, read } = useContext(Operations)!;
  const data = live.data;
  if (live.error !== undefined)
    return (
      <Link to="/activity" aria-label="Operation status unavailable" title="Operation status unavailable">
        <InProgress size={20} />?
      </Link>
    );
  const count = data?.jobs?.length ?? 0;
  const unread = data?.events?.filter((e) => !read.has(marker(e))).length ?? 0;
  return (
    <>
      {data?.jobs && count > 0 && (
        <Link to="/activity?jobs=unfinished" aria-label={"Unfinished jobs " + count} title="View unfinished jobs">
          <InProgress size={20} />
          <span className="tool-count">{count >= page.limit ? "99+" : count}</span>
        </Link>
      )}
      {data?.events && (
        <Link to="/notifications" aria-label={"Notifications " + unread + " unread"} title="View notifications">
          <Notification size={20} />
          {unread > 0 && <span className="tool-count">{unread >= page.limit ? "99+" : unread}</span>}
        </Link>
      )}
    </>
  );
}

export function NotificationsScreen() {
  const { live, read, mark, temporary } = useContext(Operations)!;
  const [severity, choose] = useState("");
  const [only, filter] = useState(false);
  return (
    <Screen title="Notifications" live={live} action={<Link to="/activity">Full activity</Link>}>
      <Loaded live={live}>
        {({ events }) => {
          if (!events) return <p>Cluster events require a cluster viewer grant.</p>;
          const shown = events.filter((e) => (!severity || severity === e.severity) && (!only || !read.has(marker(e))));
          return (
            <>
              <p>The latest 100 cluster events. Read markers stay in this browser for this device. They do not change alerts sent to your channels.</p>
              {temporary && <Notice kind="info" title="Temporary read markers" text="Allow site storage to keep read markers after leaving." />}
              <div className="filters">
                <Select id="importance" labelText="Severity" value={severity} onChange={(e) => choose(e.target.value)}>
                  <SelectItem text="All levels" value="" />
                  <SelectItem text="Errors" value="ERROR" />
                  <SelectItem text="Warnings" value="WARNING" />
                  <SelectItem text="Information" value="INFO" />
                </Select>
                <Checkbox id="unread" labelText="Unread only" checked={only} onChange={(_, v) => filter(v.checked)} />
              </div>
              <Section
                title="Recent events"
                action={
                  <Button size="md" kind="tertiary" disabled={!shown.some((e) => !read.has(marker(e)))} onClick={() => mark(shown, true)}>
                    Mark visible as read
                  </Button>
                }
              >
                <Rows
                  label="Notifications"
                  rows={shown}
                  id={marker}
                  empty="No matching notifications."
                  columns={[
                    { title: "When", cell: (e) => localTime(e.time) },
                    { title: "Event", cell: (e) => <EventMessage event={e} /> },
                    {
                      title: "Source",
                      cell: (e) =>
                        e.stack ? (
                          <Link to={"/activity?stack=" + encodeURIComponent(e.stack)}>{e.stack}</Link>
                        ) : e.node ? (
                          <Link to={"/activity?node=" + encodeURIComponent(e.node)}>{e.node}</Link>
                        ) : (
                          "Cluster"
                        ),
                    },
                    {
                      title: "Read state",
                      cell: (e) => (
                        <Button size="md" kind="ghost" onClick={() => mark([e], !read.has(marker(e)))}>
                          {read.has(marker(e)) ? "Mark unread" : "Mark read"}
                        </Button>
                      ),
                    },
                  ]}
                />
              </Section>
            </>
          );
        }}
      </Loaded>
    </Screen>
  );
}
