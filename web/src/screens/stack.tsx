import { Button, Checkbox, Modal } from "@carbon/react";
import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";

import { DesiredState, type Workload } from "../gen/firekeeper/v1/common_pb";
import type { Stack } from "../gen/firekeeper/v1/stack_pb";
import { change, deadline, stacks, workloads } from "../api";
import { Loaded, Notice, useLive } from "../live";
import { Confirm, Facts, RouteLink, Rows, Screen, Section, useAction } from "../parts";
import { WorkloadState } from "../status";
import { backupsPath } from "./backups";
import { ConversionNotice, ConvertStack } from "./convert";
import { MoveNotice, MoveStack } from "./move";
import { Previews } from "./previews";
import { targetOf, workloadPath } from "./workload";

export function StackScreen() {
  const { name = "" } = useParams();
  const live = useLive(async () => (await stacks.get({ name }, deadline())).stack!, name);
  return (
    <Screen
      title={name}
      live={live}
      action={
        <Button as={Link} to={`/apply?stack=${encodeURIComponent(name)}`} size="md">
          Edit manifest
        </Button>
      }
    >
      <Loaded live={live}>
        {(stack) => (
          <>
            <MoveNotice move={stack.move} />
            <ConversionNotice conversion={stack.conversion} />
            <Link to={`/resources?stack=${name}`}>Compare move destinations</Link>
            <OldCopies workloads={stack.workloads} />
            <WorkloadList list={stack.workloads} receivedAt={live.receivedAt} refresh={live.refresh} />
            <Section title="Volumes" action={<Link to={backupsPath(name)}>Backups</Link>}>
              <Rows
                label="Volumes"
                rows={stack.volumes}
                id={(volume) => volume.name}
                empty="This stack keeps no data in volumes."
                columns={[
                  { title: "Name", cell: (volume) => volume.name },
                  { title: "Place", cell: (volume) => (volume.existing ? <>Runtime volume <code>{volume.existing}</code></> : <code>{volume.directory}</code>) },
                  { title: "Filesystem", cell: (volume) => <code>{volume.filesystemUuid}</code> },
                ]}
              />
            </Section>
            {stack.links.length > 0 && (
              <Section title="Links">
                <Rows
                  label="Links"
                  rows={stack.links}
                  id={(link) => link.name}
                  empty=""
                  columns={[
                    { title: "Name in this stack", cell: (link) => <code>{`${link.name}:${link.port}`}</code> },
                    { title: "Leads to", cell: (link) => (link.problem ? link.workload : <Link to={`/stacks/${link.workload.split("/")[0]}`}>{link.workload}</Link>) },
                    { title: "Problem", cell: (link) => link.problem },
                  ]}
                />
              </Section>
            )}
            <Previews stack={stack} />
            <Section
              title="Details"
              action={
                <>
                  {!live.error && <ConvertStack stack={stack} refresh={live.refresh} />}
                  <MoveStack stack={stack} refresh={live.refresh} />
                  <RemoveStack stack={stack} />
                </>
              }
            >
              <Facts
                facts={[
                  ["Node", <Link to={`/nodes/${stack.node}`}>{stack.node}</Link>],
                  ["If the node is lost", stack.replaceOnUnreachable && "Another node starts the stack after 5 minutes"],
                  ["Revision", String(stack.revision)],
                  ["Preview of", stack.previewOf && <Link to={`/stacks/${stack.previewOf}`}>{stack.previewOf}</Link>],
                  ["Old data", !!stack.move?.oldDirectories.length && `${stack.move.oldDirectories.join(", ")} on ${stack.move.from}`],
                  ["Old containers", !!stack.conversion?.oldContainers.length && `${stack.conversion.oldContainers.join(", ")} (stopped). Keep them for undo.`],
                ]}
              />
            </Section>
          </>
        )}
      </Loaded>
    </Screen>
  );
}

/** Warns about a lost node that can still run the stack. */
function OldCopies({ workloads }: { workloads: Workload[] }) {
  const nodes = [...new Set(workloads.flatMap((workload) => workload.oldNodes))];
  if (nodes.length === 0) return null;
  return (
    <Notice
      kind="warning"
      title={`An old copy can still run on ${nodes.join(" and ")}`}
      text="The node did not answer, so the stack got another one. The old node deletes its copy when it is back."
    />
  );
}

/** The start of a digest is enough to tell two images apart. */
const shortDigest = (image: string) => image.replace(/(@sha256:[0-9a-f]{12})[0-9a-f]+$/, "$1");

type Action = "Start" | "Stop" | "Restart" | "Retry";

const calls = { Start: workloads.start, Stop: workloads.stop, Restart: workloads.restart, Retry: workloads.retry };

/** All workloads of one node in one request, so either every target changes or none. */
function WorkloadList({ list, receivedAt, refresh }: { list: Workload[]; receivedAt: number; refresh: () => void }) {
  const [selected, setSelected] = useState<string[]>([]);
  const [asked, setAsked] = useState<Action>();
  const { run, running, status } = useAction(refresh);
  const chosen = list.filter((workload) => selected.includes(workload.id));
  const targets = chosen.length > 0 ? chosen : list;
  const perform = (action: Action) =>
    run(action, () => change<unknown>((id) => calls[action]({ change: id, targets: targets.map(targetOf) }, deadline())));
  const toggle = (id: string, on: boolean) => setSelected(on ? [...selected, id] : selected.filter((other) => other !== id));
  const scope = chosen.length > 0 ? `${chosen.length} selected` : "all";
  return (
    <Section
      title="Workloads"
      action={
        list.length > 0 && (
          <>
            {(["Start", "Stop", "Restart"] as const).map((action) => (
              <Button key={action} kind="ghost" size="md" disabled={running} onClick={() => (action === "Start" ? perform(action) : setAsked(action))}>
                {action} {scope}
              </Button>
            ))}
          </>
        )
      }
    >
      {status}
      <Rows
        label="Workloads"
        rows={list}
        id={(workload) => workload.id}
        empty="This stack has no workloads."
        columns={[
          {
            title: "Select",
            cell: (workload) => (
              <Checkbox
                id={`select-${workload.id}`}
                labelText={`Select ${workload.name}`}
                hideLabel
                checked={selected.includes(workload.id)}
                onChange={(_, { checked }) => toggle(workload.id, checked)}
              />
            ),
          },
          { title: "Name", cell: (workload) => <Link to={workloadPath(workload)}>{workload.name}</Link> },
          { title: "State", cell: (workload) => <WorkloadState workload={workload} receivedAt={receivedAt} /> },
          { title: "Wanted", cell: (workload) => (workload.desired === DesiredState.STOPPED ? "Stopped" : "Running") },
          { title: "Address", cell: ({ url, publicUrl }) => (publicUrl || url) && <RouteLink url={publicUrl || url} /> },
          { title: "Image", cell: (workload) => (workload.image ? <code title={workload.image}>{shortDigest(workload.image)}</code> : "VM") },
        ]}
      />
      {asked && (
        <Modal
          open
          modalHeading={`${asked} ${targets.length === 1 ? targets[0].name : `${targets.length} workloads`}?`}
          primaryButtonText={asked}
          secondaryButtonText="Cancel"
          onRequestClose={() => setAsked(undefined)}
          onRequestSubmit={() => {
            setAsked(undefined);
            perform(asked);
          }}
        >
          <p>
            {targets.map((workload) => workload.name).join(", ")} {targets.length === 1 ? "gets" : "get"} a stop request and can finish its work.
          </p>
        </Modal>
      )}
    </Section>
  );
}

function RemoveStack({ stack: { name, revision, volumes } }: { stack: Stack }) {
  const navigate = useNavigate();
  return (
    <Confirm
      label="Remove stack"
      title={`Remove ${name}?`}
      confirm="Remove"
      danger
      kind="danger--ghost"
      action={() => change((id) => stacks.remove({ change: id, stack: name, revision }, deadline()))}
      done={() => navigate("/stacks")}
    >
      <p>Firekeeper stops the workloads and removes their containers and the VMs that it created. VMs and containers of other tools stay as they are. {volumes.some(({ preview }) => preview) ? "The volumes of this preview go too." : "The data in the volumes and the disks stays on the node."}</p>
    </Confirm>
  );
}
