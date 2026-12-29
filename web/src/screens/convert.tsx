import { Select, SelectItem, SkeletonText } from "@carbon/react";
import { useEffect, useState } from "react";

import { type Conversion, ConversionState, type PlanConversionResponse, type Stack } from "../gen/firekeeper/v1/stack_pb";
import { backups, change, deadline, messageOf, stacks } from "../api";
import { Notice } from "../live";
import { Command, Confirm } from "../parts";

const over = [ConversionState.SUCCEEDED, ConversionState.FAILED, ConversionState.UNDONE];

/** Puts containers of Firekeeper in the place of the existing ones, or takes that back. */
export function ConvertStack({ stack, refresh }: { stack: Stack; refresh: () => void }) {
  const [plan, setPlan] = useState<PlanConversionResponse>();
  const { conversion, name, revision } = stack;
  if (conversion && !over.includes(conversion.state)) return null;
  if (conversion?.canUndo) {
    return (
      <Confirm
        label="Undo conversion"
        title={`Go back to the old containers of ${name}`}
        confirm="Go back"
        action={() => change((id) => stacks.undoConversion({ change: id, stack: name, revision }, deadline()))}
        done={refresh}
      >
        <p>The old containers start again with the present data. Changes of the manifest since the conversion are lost.</p>
      </Confirm>
    );
  }
  if (!stack.workloads.some((workload) => workload.existing)) return null;
  return (
    <Confirm
      label="Convert containers"
      title={`Convert the existing containers of ${name}`}
      confirm="Convert"
      ready={!!plan && plan.problems.length === 0}
      action={() => change((id) => stacks.startConversion({ change: id, stack: name, manifest: plan!.manifest, revision: plan!.revision }, deadline()))}
      done={refresh}
    >
      <p>
        New containers take the place of the existing ones, with the same image and the same data. The apps stop for a short time. The old containers stay, and start again when the new ones do not
        work.
      </p>
      <ConversionPlan stack={name} plan={plan} setPlan={setPlan} />
    </Confirm>
  );
}

/** Asks only once, because the answer reads every setting of the containers. */
function ConversionPlan({ stack, plan, setPlan }: { stack: string; plan?: PlanConversionResponse; setPlan: (plan?: PlanConversionResponse) => void }) {
  const [targets, setTargets] = useState<string[]>([]);
  const [target, setTarget] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    let ended = false;
    const load = async () => {
      const names = (await backups.listBackupTargets({}, deadline())).targets.map(({ name }) => name);
      if (!ended) setTargets(names);
      const answer = await stacks.planConversion({ stack, backupTarget: target || names[0] }, deadline());
      if (!ended) setPlan(answer);
    };
    setPlan(undefined);
    setError("");
    load().catch((failure) => !ended && setError(messageOf(failure)));
    return () => {
      ended = true;
    };
  }, [stack, target, setPlan]);
  return (
    <>
      {targets.length > 1 && (
        <Select id="convert-target" labelText="Backup target" value={target || targets[0]} onChange={(event) => setTarget(event.target.value)}>
          {targets.map((name) => (
            <SelectItem key={name} value={name} text={name} />
          ))}
        </Select>
      )}
      {error && <Notice kind="error" title="There is no plan" text={error} />}
      {!plan && !error && <SkeletonText paragraph lineCount={4} />}
      {plan?.problems.map((problem) => <Notice key={problem} kind="error" title={problem} />)}
      {plan && plan.problems.length === 0 && <PlanDetails stack={stack} plan={plan} />}
    </>
  );
}

function PlanDetails({ stack, plan }: { stack: string; plan: PlanConversionResponse }) {
  return (
    <>
      {plan.warnings.map((warning) => (
        <Notice key={warning} kind="warning" title={warning} />
      ))}
      <ul className="notes" aria-label="What changes">
        {plan.notes.map((note) => (
          <li key={note}>{note}</li>
        ))}
        {plan.newSecrets.length > 0 && <li>these values become secrets: {plan.newSecrets.join(", ")}</li>}
        {plan.backedUp.length === 0 && <li>there is no backup before the change</li>}
      </ul>
      <pre className="output" tabIndex={0} aria-label="New manifest">
        {plan.manifest}
      </pre>
      <p>To change the manifest first, save it in a terminal. Then use it with -f.</p>
      <Command text={`fk convert ${stack} --manifest`} />
    </>
  );
}

const steps: Partial<Record<ConversionState, string>> = {
  [ConversionState.BACKING_UP]: "Firekeeper makes a backup. The old containers still run.",
  [ConversionState.STOPPING]: "The old containers stop.",
  [ConversionState.STARTING]: "The new containers start.",
  [ConversionState.RETURNING]: "The new containers go away, and the old ones start again.",
};

export function ConversionNotice({ conversion }: { conversion?: Conversion }) {
  if (!conversion || conversion.state === ConversionState.SUCCEEDED || conversion.state === ConversionState.UNDONE) return null;
  if (conversion.state === ConversionState.FAILED) return <Notice kind="error" title="The conversion failed" text={conversion.error} />;
  return <Notice kind="info" title="Converting the existing containers" text={`${steps[conversion.state] ?? ""} ${conversion.error}`.trim()} />;
}
