import { Button } from "@carbon/react";
import { lazy, Suspense, useState } from "react";
import { durationFromMs, durationMs, timestampDate } from "@bufbuild/protobuf/wkt";
import { Link, useParams } from "react-router";

import { bonfire } from "../appearance";
import { type CallStatus, DesiredState, Health, ObservedState, Summary, type Workload, WorkloadKind } from "../gen/firekeeper/v1/common_pb";
import { change, deadline, deploys, events, ifAllowed, workloads } from "../api";
import { Loaded, Notice, Text, useLive, useNow } from "../live";
import { Metrics } from "../metrics";
import { type Panel, Panels } from "../panels";
import { Command, Confirm, Facts, RouteLink, Rows, Screen, Section, useAction } from "../parts";
import { broken, logsExplain, State, WorkloadState } from "../status";
import { bytes, forButtons, localTime, sentence, short, word } from "../words";
import { EventRows } from "./activity";
import { Deployments } from "./deploys";
import { Logs } from "./logs";
import { type Edits, Variables } from "./variables";

const Terminal = lazy(() => import("./terminal"));

export const workloadPath = (workload: Pick<Workload, "id">) => `/workloads/${workload.id}`;

export const targetOf = (workload: Workload) => ({ workloadId: workload.id, expectedGeneration: workload.generation });

const load = async (id: string) => {
  const { workload, configuration } = await workloads.get({ id }, deadline());
  const history = await ifAllowed(events.list({ stack: workload!.stack, workload: workload!.name, page: { limit: 20 } }, deadline()));
  const versions = await deploys.list({ workloadId: id }, deadline());
  return { workload: workload!, configuration, events: history?.events, deploys: versions.deploys, pullTests: versions.pullTests, pullRequestsProblem: versions.pullRequestsProblem, commit: versions.commit, switchWarning: versions.switchWarning };
};

export function WorkloadScreen() {
  const { id = "" } = useParams();
  return <WorkloadPage key={id} id={id} />;
}

function WorkloadPage({ id }: { id: string }) {
  const live = useLive(() => load(id), id);
  // Another tab must not throw the changes away.
  const [edits, setEdits] = useState<Edits>({});
  const workload = live.data?.workload;
  const burns = workload?.fresh && [Summary.RUNNING, Summary.READY].includes(workload.summary);
  return (
    <Screen title={workload ? `${workload.stack}/${workload.name}` : "Workload"} live={live} scene={burns ? "shrine" : "shrine-dark"}>
      <Loaded live={live}>
        {(data) => (
          <>
            {bonfire && <Omen workload={data.workload} />}
            <Status workload={data.workload} receivedAt={live.receivedAt} refresh={live.refresh} />
            <Panels label="Parts of the workload" start={data.workload.status?.reason === "NOT_DEPLOYED" ? "Deployments" : logsExplain(data.workload) ? "Logs" : undefined} panels={panelsOf(data, { edits, setEdits, refresh: live.refresh })} />
          </>
        )}
      </Loaded>
    </Screen>
  );
}

interface Page {
  edits: Edits;
  setEdits: (edits: Edits) => void;
  refresh: () => void;
}

function panelsOf({ workload, configuration, events, deploys, pullTests, pullRequestsProblem, commit, switchWarning }: Awaited<ReturnType<typeof load>>, { edits, setEdits, refresh }: Page): Panel[] {
  const container = workload.kind === WorkloadKind.CONTAINER;
  return [
    {
      title: "Summary",
      content: (
        <>
          <MainFacts workload={workload} />
          <Calls calls={workload.status?.calls ?? []} />
          <Section title="Events">
            <EventRows events={events} empty="Nothing happened to this workload yet." />
          </Section>
          {container && workload.desired === DesiredState.RUNNING && <Shell workloadId={workload.id} />}
          <Connect workload={workload} />
        </>
      ),
    },
    ...(container && (deploys.length > 0 || commit || !workload.image)
      ? [{ title: "Deployments", content: <Deployments workload={workload} deploys={deploys} pullTests={pullTests} pullRequestsProblem={pullRequestsProblem} commit={commit} warning={switchWarning} refresh={refresh} /> }]
      : []),
    ...(container && !workload.existing ? [{ title: "Variables", content: <Variables workload={workload} edits={edits} setEdits={setEdits} refresh={refresh} /> }] : []),
    ...(container ? [{ title: "Logs", content: <Section title="Logs"><Logs workloadId={workload.id} /></Section> }] : []),
    { title: "Metrics", content: <Metrics node={workload.node} workloadId={workload.id} /> },
    {
      title: "Configuration",
      content: (
        <>
          <Details workload={workload} />
          <Section title="Configuration">
            <pre className="output" tabIndex={0} aria-label="Configuration">
              {configuration}
            </pre>
          </Section>
        </>
      ),
    },
  ];
}

/** The requests that the node sends to the workload at set times. */
function Calls({ calls }: { calls: CallStatus[] }) {
  if (calls.length === 0) return null;
  return (
    <Section title="Calls">
      <Rows
        label="Calls"
        rows={calls}
        id={(call) => `${call.schedule} ${call.path}`}
        empty=""
        columns={[
          { title: "Path", cell: (call) => <><code>{call.path}</code><span className="state__detail">{call.schedule}</span></> },
          { title: "Next call", cell: (call) => (call.nextAt ? localTime(call.nextAt) : "None") },
          { title: "Last call", cell: (call) => (call.last ? <State tone={call.last.problem ? "bad" : "good"} text={localTime(call.last.wantedAt)} detail={call.last.problem || "complete"} /> : "None yet") },
          { title: "Missed call", cell: (call) => (call.missedAt ? localTime(call.missedAt) : "None") },
        ]}
      />
    </Section>
  );
}

function Connect({ workload }: { workload: Workload }) {
  const name = `${workload.stack}/${workload.name}`;
  return (
    <Section title="Connect">
      <p>These commands run in a terminal.</p>
      {workload.hasSsh && <Command text={`fk ssh ${name}`} />}
      {workload.kind === WorkloadKind.CONTAINER && <Command text={`fk shell ${name}`} />}
      <Command text={workload.task ? `fk run ${name}` : `fk forward ${name} 8080`} />
    </Section>
  );
}

function Shell({ workloadId }: { workloadId: string }) {
  const [open, setOpen] = useState(false);
  return (
    <Section title="Terminal">
      {open ? (
        <Suspense fallback={null}>
          <Terminal workloadId={workloadId} close={() => setOpen(false)} />
        </Suspense>
      ) : (
        <div className="actions actions--start">
          <Button size="md" kind="tertiary" onClick={() => setOpen(true)}>
            Open terminal
          </Button>
        </div>
      )}
    </Section>
  );
}

/** The great words of a death, and of a fire that burns again while the page is open. */
function Omen({ workload }: { workload: Workload }) {
  const [broke, setBroke] = useState(false);
  if (broken(workload) && !broke) setBroke(true);
  if (workload.summary === Summary.FAILED) return <p className="omen">Run failed</p>;
  if (workload.summary === Summary.BLOCKED) return <p className="omen">{workload.status?.reason === "CRASH_LOOP" ? "Container died" : "Blocked"}</p>;
  if (broke && workload.fresh && workload.summary === Summary.RUNNING) return <p className="omen omen--lit" role="status">Bonfire lit</p>;
  return null;
}

/** The state, its problems and the actions. They stay in view, whatever panel is open. */
function Status({ workload, receivedAt, refresh }: { workload: Workload; receivedAt: number; refresh: () => void }) {
  const { status } = workload;
  return (
    <section className={bonfire ? "plate" : "section"}>
      <WorkloadState workload={workload} receivedAt={receivedAt} />
      {workload.advice && <Notice kind="error" title={sentence(status?.detail || "Blocked")} text={forButtons(workload.advice)} />}
      {workload.warning && <Notice kind="warning" title="Data outside a volume" text={workload.warning} />}
      <Actions workload={workload} refresh={refresh} />
    </section>
  );
}

function MainFacts({ workload }: { workload: Workload }) {
  const now = useNow();
  const { status, task } = workload;
  const last = status?.task?.last;
  const started = status?.startedAt && workload.fresh && status.state === ObservedState.RUNNING;
  return (
    <Facts
      facts={[
        ["Address", workload.url && <RouteLink url={workload.url} />],
        ["Public address", workload.publicUrl ? <RouteLink url={workload.publicUrl} /> : workload.publicProblem && <>Not open yet. <Text text={workload.publicProblem} /></>],
        ["Node", <Link to={`/nodes/${workload.node}`}>{workload.node}</Link>],
        ["Stack", <Link to={`/stacks/${workload.stack}`}>{workload.stack}</Link>],
        ["Schedule", task && (task.schedule ? <code>{task.schedule}</code> : "Only on request")],
        ["Next run", status?.task?.nextAt && localTime(status.task.nextAt)],
        ["Last run", last && `${localTime(last.wantedAt)}, ${last.problem || "complete"}`],
        ["Missed run", status?.task?.missedAt && localTime(status.task.missedAt)],
        ["Health", !task && workload.fresh && !!status?.health && word(Health, status.health)],
        ["Running for", started ? short(now - timestampDate(status.startedAt!).getTime()) : ""],
        ["Awake until", workload.fresh && status?.awakeUntil ? timestampDate(status.awakeUntil).toLocaleString() : ""],
      ]}
    />
  );
}

/** Facts that a person needs now and then. */
function Details({ workload }: { workload: Workload }) {
  const { status, task } = workload;
  return (
    <Section title="Details">
      <Facts
        facts={[
          ["Reason", workload.fresh && status?.reason && <code>{status.reason}</code>],
          ["Wanted", word(DesiredState, workload.desired)],
          ["Generation", `${status?.observedGeneration ?? 0} of ${workload.generation}`],
          ["Stops a run after", task?.timeout && short(durationMs(task.timeout))],
          ["Sleeps after", workload.freezeAfter ? `${short(durationMs(workload.freezeAfter))} without use` : ""],
          ["Stops after", workload.stopAfter ? `${short(durationMs(workload.stopAfter))} of sleep` : ""],
          ["Origin", workload.existing ? "Created by another tool" : ""],
          ["Local network", workload.isolated ? "Blocked" : ""],
          ["Memory limit", workload.memoryBytes ? bytes(workload.memoryBytes) : ""],
          ["Image", workload.image && <code>{workload.image}</code>],
          ["Digest", status?.imageDigest && <code>{status.imageDigest}</code>],
        ]}
      />
    </Section>
  );
}

function Actions({ workload, refresh }: { workload: Workload; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  const targets = [targetOf(workload)];
  const name = `${workload.stack}/${workload.name}`;
  const blocked = workload.summary === Summary.BLOCKED;
  const lease = workload.status?.awakeUntil;
  const operation = workload.status?.operationId ?? "";
  const uncertain = blocked && workload.status?.reason === "OPERATION_UNKNOWN";
  const ignoresStop = blocked && workload.status?.reason === "STOP_TIMEOUT";
  return (
    <>
      <div className="actions actions--start">
        {blocked && !uncertain && (
          <Button size="md" disabled={running} onClick={() => run("Retry", () => change((id) => workloads.retry({ change: id, targets }, deadline())))}>
            Retry
          </Button>
        )}
        {uncertain && (
          <Confirm
            label="Mark as resolved"
            title="Did you check the workload on its host?"
            confirm="I checked it"
            kind="primary"
            action={() => change((id) => workloads.resolve({ change: id, target: targets[0], operationId: operation }, deadline()))}
            done={refresh}
          >
            <p>Firekeeper does not know whether its last step happened. It looks at the host again and continues from there.</p>
          </Confirm>
        )}
        {workload.desired === DesiredState.STOPPED ? (
          <Button size="md" kind={blocked ? "ghost" : "primary"} disabled={running} onClick={() => run("Start", () => change((id) => workloads.start({ change: id, targets }, deadline())))}>
            Start
          </Button>
        ) : (
          <>
            {workload.task ? (
              <Button size="md" kind={blocked ? "ghost" : "primary"} disabled={running || workload.summary === Summary.RUNNING} onClick={() => run("Run", () => change((id) => workloads.run({ change: id, target: targets[0] }, deadline())))}>
                Run now
              </Button>
            ) : (
              <Confirm
                label="Restart"
                title={`Restart ${name}?`}
                confirm="Restart"
                kind={blocked ? "ghost" : "tertiary"}
                action={() => change((id) => workloads.restart({ change: id, targets }, deadline()))}
                done={refresh}
              >
                <p>The workload gets a stop request first and can finish its work.</p>
              </Confirm>
            )}
            <Confirm label="Stop" title={`Stop ${name}?`} confirm="Stop" action={() => change((id) => workloads.stop({ change: id, targets }, deadline()))} done={refresh}>
              <p>{workload.task ? "It does not run until somebody starts it again. A run that happens now ends." : "It stays stopped until somebody starts it, also after a restart of the node."}</p>
            </Confirm>
          </>
        )}
        {workload.freezeAfter && workload.desired === DesiredState.RUNNING && (
          <Button size="md" kind="tertiary" disabled={running} onClick={() => run(lease ? "Let it sleep" : "Keep awake", () => change((id) => workloads.keepAwake({ change: id, workloadId: workload.id, duration: durationFromMs(lease ? 0 : 2 * 60 * 60 * 1000) }, deadline())))}>
            {lease ? "Let it sleep" : "Keep awake for 2 hours"}
          </Button>
        )}
        {ignoresStop && (
          <Confirm
            label="Force stop"
            title={`Kill ${name}?`}
            confirm="Kill"
            danger
            kind="danger--ghost"
            action={() => change((id) => workloads.stop({ change: id, targets, force: true }, deadline()))}
            done={refresh}
          >
            <p>The workload ends at once and can lose data that it did not save.</p>
          </Confirm>
        )}
      </div>
      {status}
    </>
  );
}
