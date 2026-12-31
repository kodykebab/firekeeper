import { Button, RadioButton, RadioButtonGroup, Select, SelectItem, TextInput } from "@carbon/react";
import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";

import { type Backup, BackupAction, type BackupRequest, type StackBackups } from "../gen/firekeeper/v1/backup_pb";
import type { Node } from "../gen/firekeeper/v1/node_pb";
import { backups, change, deadline, nodes } from "../api";
import { Loaded, Notice, useLive } from "../live";
import { Command, Confirm, Facts, Rows, Screen, Section, useAction } from "../parts";
import { BackupState, failedCheck } from "../status";
import { bytes, localTime, word } from "../words";

const load = (name: string) => async () => {
  const [list, nodeList] = await Promise.all([backups.listBackups({}, deadline()), nodes.list({}, deadline())]);
  const stack = list.stacks.find(({ stack }) => stack === name);
  if (!stack) throw new Error(`The stack ${name} does not exist`);
  return { stack, nodes: nodeList.nodes };
};

export function StackBackupsScreen() {
  const { name = "" } = useParams();
  const [params] = useSearchParams();
  const extract = params.get("extract");
  const live = useLive(load(name), name);
  const { run, running, status } = useAction(live.refresh);
  const stack = live.data?.stack;
  const start = () => run("Request the backup", () => change((id) => backups.startBackup({ change: id, stack: name }, deadline())));
  const check = () => run("Request the check", () => change((id) => backups.checkBackup({ change: id, stack: name }, deadline())));
  return (
    <Screen
      title={`Backups of ${name}`}
      live={live}
      action={
        stack?.target && (
          <Button size="md" disabled={running || isOpen(stack.request)} onClick={start}>
            Back up now
          </Button>
        )
      }
    >
      {status}
      <Loaded live={live}>
        {({ stack, nodes }) => (
          <>
            <Problems stack={stack} refresh={live.refresh} />
            <Section
              title="Protection"
              action={
                stack.target && stack.volumes.length > 0 && stack.backups.length > 0 && (
                  <Button size="md" kind="ghost" disabled={running || isOpen(stack.request)} onClick={check}>
                    Check the newest backup
                  </Button>
                )
              }
            >
              <Facts
                facts={[
                  ["State", <BackupState stack={stack} />],
                  ["Target", stack.target],
                  ["Next backup", stack.nextAt && localTime(stack.nextAt)],
                  ["Not included", stack.excludedVolumes.join(", ")],
                  ["Last check", stack.target && checkText(stack)],
                  ["Last request", stack.request && requestText(stack.request)],
                ]}
              />
              {!stack.target && stack.node && <Protect stack={stack} />}
            </Section>
            {extract !== null && <p>Choose a point to extract on {extract}. Check its target, space and contents before applying the recovered manifest.</p>}
            <Section title="Backups">
              <Rows
                label="Backups"
                rows={stack.backups}
                id={(backup) => backup.id}
                empty="No backups yet."
                columns={[
                  { title: "Time", cell: (backup) => localTime(backup.at) },
                  { title: "Size", cell: (backup) => bytes(backup.sizeBytes) },
                  { title: "Files", cell: (backup) => <FilesLink stack={stack} backup={backup} /> },
                  { title: "Volumes", cell: (backup) => backup.volumes.join(", ") || "-" },
                  { title: "Dumps", cell: (backup) => backup.dumps.join(", ") || "-" },
                  { title: "Actions", cell: (backup) => <Restore key={extract} extract={extract} stack={stack} backup={backup} nodes={nodes} refresh={live.refresh} /> },
                ]}
              />
            </Section>
          </>
        )}
      </Loaded>
    </Screen>
  );
}

/** Only the node of the stack has the key, and only for the target that the stack uses now. */
function FilesLink({ stack, backup }: { stack: StackBackups; backup: Backup }) {
  const count = backup.files.toLocaleString();
  if (!stack.node || backup.target !== stack.target) return count;
  return <Link to={`/backups/${stack.stack}/${backup.id}`} aria-label={`${count} files of ${localTime(backup.at)}`}>{count}</Link>;
}

const isOpen = (request?: BackupRequest) => request !== undefined && request.finishedAt === undefined;

function checkText({ check, skipsCheck }: StackBackups): string {
  if (!check) return skipsCheck ? "Off, the manifest has check: false" : "Not yet";
  return `${localTime(check.at)}, ${check.error || "the apps started from the backup"}`;
}

function requestText(request: BackupRequest): string {
  const text = `${word(BackupAction, request.action)} on ${request.node}`;
  if (isOpen(request)) return `${text}, not complete yet`;
  return request.error ? `${text}, failed: ${request.error}` : `${text}, complete since ${localTime(request.finishedAt)}`;
}

function Problems({ stack, refresh }: { stack: StackBackups; refresh: () => void }) {
  return (
    <>
      {stack.error && <Notice kind="error" title={`The backup failed at ${localTime(stack.failedAt)}`} text={stack.error} />}
      {stack.request?.error && stack.request.error !== stack.error && <Notice kind="error" title="The last request failed" text={stack.request.error} />}
      {failedCheck(stack) && <Notice kind="error" title="The apps did not start from the newest backup" text={stack.check?.error ?? ""} />}
      {stack.replacedAt && (
        <Section
          title="Replaced data"
          action={
            <Confirm
              label="Delete replaced data"
              title={`Delete the replaced data of ${stack.stack}?`}
              confirm="Delete"
              danger
              kind="danger--ghost"
              action={() => change((id) => backups.discardReplaced({ change: id, stack: stack.stack }, deadline()))}
              done={refresh}
            >
              <p>This deletes what the volumes held before the last restores. Check first that the app works.</p>
            </Confirm>
          }
        >
          <p>A restore replaced the data at {localTime(stack.replacedAt)}. The volumes still hold the old data, which needs space.</p>
        </Section>
      )}
    </>
  );
}

function Protect({ stack }: { stack: StackBackups }) {
  return (
    <div className="stack">
      <p>Nothing copies {stack.volumes.length > 0 ? `the data in ${stack.volumes.join(", ")}` : "this stack"}. Add a target, and name it in the manifest:</p>
      <Command text="backup: { target: NAME }" />
    </div>
  );
}

function Restore({ stack, backup, nodes, refresh, extract }: { extract: string | null; stack: StackBackups; backup: Backup; nodes: Node[]; refresh: () => void }) {
  const guided = extract !== null;
  const available = nodes.some((n) => n.name === extract && n.name !== stack.node && n.approved && n.ready);
  const canReplace = !guided && stack.target !== "" && backup.volumes.length > 0;
  const [inPlace, setInPlace] = useState(canReplace);
  const [node, setNode] = useState(extract ?? (stack.node || nodes[0]?.name || ""));
  const [directory, setDirectory] = useState("");
  const restore = () => {
    if (guided && !available) throw new Error("Return to Recovery and choose another ready host.");
    if (inPlace) return change((id) => backups.restoreBackup({ change: id, stack: stack.stack, backupId: backup.id }, deadline()));
    if (!directory.startsWith("/")) throw new Error("Enter the full path of an empty directory.");
    return change((id) => backups.extractBackup({ change: id, stack: stack.stack, backupId: backup.id, node, directory }, deadline()));
  };
  const field = `${backup.id}-`;
  return (
    <Confirm label={guided ? "Extract copy" : "Restore"} title={`Restore ${stack.stack}`} confirm={guided ? "Extract copy" : "Restore"} ready={!guided || (available && directory.startsWith("/"))} disabled={isOpen(stack.request)} action={restore} done={refresh}>
      <p>The backup is from {localTime(backup.at)}.</p>
      {guided ? <p>{available ? "Only an empty directory on the selected host will receive this copy." : "Return to Recovery and choose another ready host."}</p> : <RadioButtonGroup legendText="Where to" name={`${field}place`} orientation="vertical" valueSelected={inPlace ? "volumes" : "directory"} onChange={(value) => setInPlace(value === "volumes")}>
        <RadioButton id={`${field}volumes`} labelText="Back into the volumes of the stack" value="volumes" disabled={!canReplace} />
        <RadioButton id={`${field}directory`} labelText="Into an empty directory" value="directory" />
      </RadioButtonGroup>}
      {inPlace ? (
        <p>The containers of the stack stop for a moment. The present data stays in the volumes until you delete it.</p>
      ) : (
        <>
          <p>The volumes, the dumps and a changed manifest go into the directory. The stack stays as it is. Create the directory on the node first:</p>
          <Command text="sudo install -d -o firekeeper -m 700 DIRECTORY" />
          <Select id={`${field}node`} labelText="Node" disabled={guided} value={node} onChange={(event) => setNode(event.target.value)}>
            {nodes.map(({ name }) => (
              <SelectItem key={name} value={name} text={name} />
            ))}
          </Select>
          <TextInput id={`${field}path`} labelText="Directory" placeholder="/srv/restored/notes" value={directory} onChange={(event) => setDirectory(event.target.value)} />
        </>
      )}
    </Confirm>
  );
}
