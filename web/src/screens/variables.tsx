import { Button, Checkbox, PasswordInput, TextArea, TextInput } from "@carbon/react";
import { useState } from "react";

import { DesiredState, type Workload } from "../gen/firekeeper/v1/common_pb";
import type { Variable } from "../gen/firekeeper/v1/workload_pb";
import { change, deadline, workloads } from "../api";
import { AddDatabase } from "../databases";
import { Loaded, Notice, useLive } from "../live";
import { Confirm, Rows, Section, useAction } from "../parts";
import { State } from "../status";
import { targetOf } from "./workload";

/** A change that nobody saved yet. A removal has no value. */
export interface Edit {
  value?: string;
  isSecret?: boolean;
}

export type Edits = Record<string, Edit>;

interface Row {
  name: string;
  saved?: Variable;
  edit?: Edit;
}

interface VariablesProps {
  workload: Workload;
  edits: Edits;
  setEdits: (edits: Edits) => void;
  refresh: () => void;
}

/** The environment of a container. The changes wait here, and one restart applies all of them. */
export function Variables({ workload, edits, setEdits, refresh }: VariablesProps) {
  const live = useLive(() => workloads.listVariables({ workloadId: workload.id }, deadline()), workload.id);
  const [warnings, setWarnings] = useState<string[]>([]);
  return (
    <Loaded live={live}>
      {({ variables, locked }) => {
        const saved = Object.fromEntries(variables.map((variable) => [variable.name, variable]));
        const rows = [...new Set([...Object.keys(saved), ...Object.keys(edits)])].sort().map((name) => ({ name, saved: saved[name], edit: edits[name] }));
        const add = (more: Edits) => setEdits(withoutRepeats({ ...edits, ...more }, saved));
        const undo = (name: string) => setEdits(Object.fromEntries(Object.entries(edits).filter(([other]) => other !== name)));
        return (
          <Section
            title="Variables"
            action={
              !locked && (
                <>
                  <AddDatabase
                    workload={workload}
                    refresh={() => {
                      live.refresh();
                      refresh();
                    }}
                  />
                  <PasteVariables add={add} warn={setWarnings} />
                  <EditVariable label="Add variable" kind="tertiary" row={{ name: "" }} add={add} />
                </>
              )
            }
          >
            <p>{locked ? `Nobody can change these here, because ${locked}.` : "The app reads these at its start. A manifest in a file does not know your changes here, so change it there too before its next apply."}</p>
            {warnings.map((warning) => (
              <Notice key={warning} kind="warning" title="Check the values" text={warning} />
            ))}
            <Rows
              label="Variables"
              rows={rows}
              id={(row) => row.name}
              empty="This workload has no variables."
              columns={[
                { title: "Name", cell: (row) => <code>{row.name}</code> },
                { title: "Value", cell: (row) => <Value row={row} /> },
                ...(locked ? [] : [{ title: "Action", cell: (row: Row) => <RowActions row={row} add={add} undo={() => undo(row.name)} /> }]),
              ]}
            />
            <SaveChanges
              workload={workload}
              edits={edits}
              discard={() => {
                setEdits({});
                setWarnings([]);
              }}
              refresh={() => {
                live.refresh();
                refresh();
              }}
            />
          </Section>
        );
      }}
    </Loaded>
  );
}

/** Leaves out a plain value that the workload has already. */
const withoutRepeats = (edits: Edits, saved: Record<string, Variable>): Edits =>
  Object.fromEntries(Object.entries(edits).filter(([name, { value, isSecret }]) => isSecret || value === undefined || !saved[name] || !!saved[name].secret || saved[name].value !== value));

function Value({ row: { saved, edit } }: { row: Row }) {
  if (edit?.value === undefined && edit) return <State tone="warning" text="Will be removed" detail={saved?.secret && `The secret ${saved.secret} stays saved.`} />;
  if (edit) return <State tone="active" text={edit.isSecret ? "New secret value" : edit.value || "Empty"} detail={saved ? "Not saved yet" : "New, not saved yet"} />;
  if (!saved?.secret) return <code>{saved?.value}</code>;
  return (
    <>
      Secret <code>{saved.secret}</code>
      {saved.secretUsers.length > 0 && `, also in ${saved.secretUsers.join(" and ")}`}
    </>
  );
}

function RowActions({ row, add, undo }: { row: Row; add: (edits: Edits) => void; undo: () => void }) {
  return (
    <div className="actions actions--start">
      {(!row.edit || row.edit.value !== undefined) && <EditVariable key={JSON.stringify(row.edit)} label="Edit" kind="ghost" row={row} add={add} />}
      {row.edit ? (
        <Button size="md" kind="ghost" onClick={undo}>
          Undo
        </Button>
      ) : (
        <Button size="md" kind="ghost" onClick={() => add({ [row.name]: {} })}>
          Remove
        </Button>
      )}
    </div>
  );
}

function EditVariable({ label, kind, row, add }: { label: string; kind: "ghost" | "tertiary"; row: Row; add: (edits: Edits) => void }) {
  const { saved, edit } = row;
  const start = { name: row.name, value: edit?.value ?? saved?.value ?? "", isSecret: edit?.isSecret ?? !!saved?.secret };
  const [draft, setDraft] = useState(start);
  const id = `variable-${row.name || "new"}`;
  const shared = saved?.secretUsers ?? [];
  const keep = async () => {
    const name = draft.name.trim();
    if (!name || name.includes("=")) throw new Error("Enter a name without an equals sign.");
    if (draft.isSecret && !draft.value) throw new Error("Enter the value of the secret.");
    add({ [name]: { value: draft.value, isSecret: draft.isSecret } });
    if (!row.name) setDraft(start);
  };
  return (
    <Confirm label={label} title={row.name ? `Edit ${row.name}` : "Add a variable"} confirm="Add to changes" kind={kind} action={keep} done={() => {}}>
      {!row.name && <TextInput id={`${id}-name`} labelText="Name" value={draft.name} onChange={(event) => setDraft({ ...draft, name: event.target.value })} />}
      {draft.isSecret ? (
        <PasswordInput
          id={`${id}-value`} labelText="Value" autoComplete="off" helperText="For a value with more than one line, use Paste .env." value={draft.value}
          onChange={(event) => setDraft({ ...draft, value: event.target.value })}
        />
      ) : (
        <TextArea id={`${id}-value`} labelText="Value" rows={2} value={draft.value} onChange={(event) => setDraft({ ...draft, value: event.target.value })} />
      )}
      <Checkbox
        id={`${id}-secret`} labelText="This is a secret" helperText="Nobody can read the value again. Only an admin of the cluster can save it."
        checked={draft.isSecret} onChange={(_, { checked }) => setDraft({ ...draft, isSecret: checked })}
      />
      {draft.isSecret && shared.length > 0 && <Notice kind="info" title="Other workloads use this secret" text={`${shared.join(" and ")} gets the new value at the next restart.`} />}
    </Confirm>
  );
}

function PasteVariables({ add, warn }: { add: (edits: Edits) => void; warn: (warnings: string[]) => void }) {
  const [text, setText] = useState("");
  const read = async () => {
    const draft = await workloads.draftVariables({ dotEnv: text }, deadline());
    if (draft.variables.length === 0) throw new Error("The text has no variables.");
    add(Object.fromEntries(draft.variables.map(({ name, value, isSecret }) => [name, { value, isSecret }])));
    warn(draft.warnings);
    setText("");
  };
  return (
    <Confirm label="Paste .env" title="Paste the content of a .env file" confirm="Add to changes" action={read} done={() => {}}>
      <p>What looks like a password or a token becomes a secret. You can change that before you save.</p>
      <TextArea id="variables-text" labelText="Content" rows={8} placeholder="LOG_LEVEL=info" value={text} onChange={(event) => setText(event.target.value)} />
    </Confirm>
  );
}

/** The bar with all changes. It stays in view below a long list. */
function SaveChanges({ workload, edits, discard, refresh }: { workload: Workload; edits: Edits; discard: () => void; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  const count = Object.keys(edits).length;
  const restarts = workload.desired === DesiredState.RUNNING && !workload.task;
  const save = async () => {
    const changes = Object.entries(edits).map(([name, edit]) => ({ name, to: toOf(edit) }));
    if (await run("Save", () => change((id) => workloads.setVariables({ change: id, target: targetOf(workload), changes }, deadline())))) discard();
  };
  if (count === 0) return null;
  return (
    <div className="changes" role="region" aria-label="Changes">
      <strong>{count === 1 ? "1 change" : `${count} changes`}</strong>
      <Button size="md" disabled={running} onClick={save}>
        {restarts ? "Save and restart" : "Save"}
      </Button>
      <Button size="md" kind="ghost" disabled={running} onClick={discard}>
        Discard
      </Button>
      {status}
    </div>
  );
}

function toOf({ value, isSecret }: Edit) {
  if (value === undefined) return { case: "remove" as const, value: true };
  if (isSecret) return { case: "secretValue" as const, value: new TextEncoder().encode(value) };
  return { case: "value" as const, value };
}
