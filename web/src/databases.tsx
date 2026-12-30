import { Checkbox, CheckboxGroup, Select, SelectItem } from "@carbon/react";
import { useState } from "react";

import type { Workload } from "./gen/firekeeper/v1/common_pb";
import { Database, PlannedChange, type StackPlan } from "./gen/firekeeper/v1/stack_pb";
import { backups, change, deadline, ifAllowed, stacks } from "./api";
import { useLive } from "./live";
import { Confirm } from "./parts";

const kinds = [
  { database: Database.POSTGRES, name: "postgres", title: "PostgreSQL", variable: "DATABASE_URL", about: "For the data of the app" },
  { database: Database.REDIS, name: "redis", title: "Redis (Valkey)", variable: "REDIS_URL", about: "For a cache or a queue" },
];

/** An undefined target means that nobody chose yet, so the first one counts. */
export interface DatabaseChoice {
  databases: Database[];
  target?: string;
}

/** The names of the backup targets, or undefined until they are known. */
export function useTargets(): string[] | undefined {
  const live = useLive(async () => (await ifAllowed(backups.listBackupTargets({}, deadline())))?.targets.map(({ name }) => name) ?? []);
  return live.data;
}

export const databasesFor = ({ databases, target }: DatabaseChoice, targets: string[], stack: string, workload: string) =>
  databases.map((database) => ({ stack, workload, database, backupTarget: target ?? targets[0] ?? "" }));

/** The names of the workloads that run the databases. */
export const databaseNames = (databases: Database[]) => kinds.filter(({ database }) => databases.includes(database)).map(({ name }) => name);

interface FieldsProps {
  choice: DatabaseChoice;
  setChoice: (choice: DatabaseChoice) => void;
  targets?: string[];
  /** Says for a database which file mentions it. */
  reasons?: Partial<Record<Database, string>>;
}

export function DatabaseFields({ choice, setChoice, targets, reasons = {} }: FieldsProps) {
  const { databases, target } = choice;
  return (
    <>
      <CheckboxGroup legendText="Databases">
        {kinds.map(({ database, title, variable, about }) => (
          <Checkbox
            key={database} id={`database-${database}`} labelText={title}
            helperText={`${reasons[database] ? `${reasons[database]} has a client for it` : about}. The app gets the address in ${variable}.`}
            checked={databases.includes(database)}
            onChange={(_, { checked }) => setChoice({ ...choice, databases: checked ? [...databases, database] : databases.filter((other) => other !== database) })}
          />
        ))}
      </CheckboxGroup>
      {databases.length > 0 && targets && (
        <Select
          id="database-target" labelText="Backup every night" value={target ?? targets[0] ?? ""} onChange={(event) => setChoice({ ...choice, target: event.target.value })}
          helperText={targets.length === 0 && "Without a backup, a broken disk loses the data. Add a target on the page Backups."}
        >
          {targets.map((name) => <SelectItem key={name} value={name} text={`To ${name}`} />)}
          <SelectItem value="" text={targets.length > 0 ? "No backup" : "No backup target yet"} />
        </Select>
      )}
    </>
  );
}

/** Plans and applies in one step, for a change that needs no look at the plan. The check can refuse the plan. */
export async function applyNow(manifest: string, databases: ReturnType<typeof databasesFor>, check?: (plan: StackPlan) => void): Promise<StackPlan> {
  const [plan] = (await stacks.plan({ manifest, databases }, deadline())).stacks;
  check?.(plan);
  await change((id) => stacks.apply({ change: id, manifest, databases, revisions: { [plan.stack]: plan.revision }, nodes: { [plan.stack]: plan.node } }, deadline()));
  return plan;
}

/** Creates a database next to an app that exists. */
export function AddDatabase({ workload, refresh }: { workload: Workload; refresh: () => void }) {
  const targets = useTargets();
  const [choice, setChoice] = useState<DatabaseChoice>({ databases: [] });
  const add = async () => {
    if (choice.databases.length === 0) throw new Error("Choose a database.");
    const { manifest } = await stacks.export({ name: workload.stack }, deadline());
    await applyNow(manifest, databasesFor(choice, targets ?? [], workload.stack, workload.name), ({ workloads }) => {
      if (workloads.every(({ change }) => change === PlannedChange.NONE)) throw new Error("The app has this database already.");
    });
  };
  const done = () => {
    setChoice({ databases: [] });
    refresh();
  };
  return (
    <Confirm label="Add database" title={`Add a database to ${workload.stack}/${workload.name}`} confirm="Add and restart" kind="tertiary" ready={!!targets} action={add} done={done}>
      <p>The database runs in the same stack, and only this stack can reach it. The app restarts once. A stack with backups keeps its target.</p>
      <DatabaseFields choice={choice} setChoice={setChoice} targets={targets} />
    </Confirm>
  );
}
