import { Button, Select, SelectItem, TextInput } from "@carbon/react";
import { useState } from "react";
import { Link, useSearchParams } from "react-router";

import { type Event, type Job } from "../gen/firekeeper/v1/workload_pb";
import { deadline, events, jobs } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { JobStatus, State } from "../status";
import { localTime, phrase } from "../words";

const firstPage = 25;

export function ActivityScreen() {
  const [filters, setFilters] = useSearchParams();
  const stack = filters.get("stack") ?? "";
  const node = filters.get("node") ?? "";
  const unfinishedOnly = filters.get("jobs") === "unfinished";
  const [limit, setLimit] = useState(firstPage);
  const live = useLive(async () => {
    const page = { limit };
    const [jobList, eventList] = await Promise.all([
      jobs.list({ page, unfinishedOnly }, deadline()),
      events.list({ page, node, stack }, deadline()),
    ]);
    return { jobs: jobList.jobs, events: eventList.events };
  }, `${filters} ${limit}`);
  const set = (name: string, value: string) =>
    setFilters(
      (last) => {
        if (value) last.set(name, value);
        else last.delete(name);
        return last;
      },
      { replace: true },
    );
  return (
    <Screen title="Activity" live={live}>
      <div className="filters">
        <Select id="jobs" labelText="Jobs" value={unfinishedOnly ? "unfinished" : ""} onChange={(event) => set("jobs", event.target.value)}>
          <SelectItem value="" text="All jobs" />
          <SelectItem value="unfinished" text="Unfinished jobs" />
        </Select>
        <TextInput id="node" labelText="Events of node" placeholder="Any" value={node} onChange={(event) => set("node", event.target.value)} />
        <TextInput id="stack" labelText="Events of stack" placeholder="Any" value={stack} onChange={(event) => set("stack", event.target.value)} />
      </div>
      <Loaded live={live}>
        {(data) => (
          <>
            <Section title="Jobs">
              <JobRows jobs={data.jobs} />
            </Section>
            <Section title="Events">
              <EventRows events={data.events} empty="No events match." />
            </Section>
            {(data.jobs.length === limit || data.events.length === limit) && (
              <Button kind="ghost" onClick={() => setLimit(limit + firstPage * 3)}>
                Show older
              </Button>
            )}
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function JobRows({ jobs }: { jobs: Job[] }) {
  return (
    <Rows
      label="Jobs"
      rows={jobs}
      id={(job) => job.id}
      empty="No jobs match."
      columns={[
        { title: "Time", cell: (job) => localTime(job.createdAt) },
        { title: "Job", cell: (job) => <>{job.kind} <Link to={`/workloads/${job.workloadId}`}>{job.stack}/{job.workload}</Link></> },
        { title: "State", cell: (job) => <JobStatus state={job.state} reason={[job.reason && phrase(job.reason), job.detail].filter(Boolean).join(": ")} /> },
        { title: "By", cell: (job) => job.actor },
      ]}
    />
  );
}

const severityTones = { WARNING: "warning", ERROR: "bad" } as const;

export function EventRows({ events, empty }: { events?: Event[]; empty: string }) {
  if (!events) return <p className="empty">The role of this device does not include the events.</p>;
  return (
    <Rows
      label="Events"
      rows={events}
      id={(event) => String(event.id)}
      empty={empty}
      columns={[
        { title: "Time", cell: (event) => localTime(event.time) },
        { title: "Event", cell: (event) => <EventMessage event={event} /> },
        { title: "About", cell: (event) => (event.stack ? [event.stack, event.workload].filter(Boolean).join("/") : event.node || "-") },
        { title: "By", cell: (event) => event.actor || "-" },
      ]}
    />
  );
}

export function EventMessage({ event }: { event: Event }) {
  const tone = severityTones[event.severity as keyof typeof severityTones] ?? "info";
  return <State tone={tone} text={event.message} detail={event.kind} />;
}
