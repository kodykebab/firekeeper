import { durationMs } from "@bufbuild/protobuf/wkt";
import { Button, CodeSnippet, Modal, Select, SelectItem, SkeletonText } from "@carbon/react";
import { useEffect, useRef, useState } from "react";

import { type Conversion, ConversionState, type PlanConversionResponse, type Stack } from "../gen/firekeeper/v1/stack_pb";
import { backups, change, clusterAdmin, deadline, messageOf, stacks } from "../api";
import { Notice, useLive } from "../live";
import { Facts, useAction } from "../parts";
import { bytes, short } from "../words";

const over = [ConversionState.SUCCEEDED, ConversionState.FAILED, ConversionState.UNDONE];

interface ConversionProps {
  stack: Stack;
  refresh: () => void;
}

export function ConvertStack({ stack, refresh }: ConversionProps) {
  const { conversion } = stack;
  if (conversion && !over.includes(conversion.state)) return null;
  if (!conversion?.canUndo && !stack.workloads.some((workload) => workload.existing)) return null;
  return <ConversionAction key={stack.name} stack={stack} refresh={refresh} />;
}

function ConversionAction({ stack, refresh }: ConversionProps) {
  const admin = useLive(clusterAdmin);
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  if (!admin.data || admin.error) return null;
  const close = () => {
    setOpen(false);
    button.current?.focus();
  };
  return (
    <>
      <Button ref={button} kind="ghost" size="md" onClick={() => setOpen(true)}>
        {stack.conversion?.canUndo ? "Undo conversion" : "Convert containers"}
      </Button>
      {open && <ConversionDialog stack={stack} refresh={refresh} close={close} />}
    </>
  );
}

/** Each opening gets a new plan. Reading container settings is too expensive to poll. */
function ConversionDialog({ stack, refresh, close }: ConversionProps & { close: () => void }) {
  const { name } = stack;
  const [revision] = useState(stack.revision);
  const [undo] = useState(!!stack.conversion?.canUndo);
  const [targets, setTargets] = useState<string[]>([]);
  const [target, setTarget] = useState("");
  const [plan, setPlan] = useState<PlanConversionResponse>();
  const [problem, setProblem] = useState("");
  const { run, running, status, error } = useAction(close);
  useEffect(() => {
    if (undo) return;
    let ended = false;
    const load = async () => {
      const names = (await backups.listBackupTargets({}, deadline())).targets.map(({ name }) => name);
      if (ended) return;
      setTargets(names);
      if (target && !names.includes(target)) throw new Error("This backup target is gone. Close and review the plan again.");
      const backupTarget = target || names[0];
      const answer = await stacks.planConversion({ stack: name, backupTarget }, deadline());
      if (ended) return;
      if (answer.problems.length === 0 && (!answer.manifest.trim() || (answer.backupTarget && answer.backupTarget !== backupTarget)))
        throw new Error("The plan is incomplete or uses a different backup target. Close and review the plan again.");
      setPlan(answer);
    };
    load().catch((failure) => !ended && setProblem(messageOf(failure)));
    return () => {
      ended = true;
    };
  }, [name, target, undo]);
  const changed = undo !== !!stack.conversion?.canUndo || revision !== stack.revision || (plan && !plan.problems.length && plan.revision !== revision);
  const ready = !changed && !error && !running && (undo || (plan && !plan.problems.length));
  const submit = () => {
    if (!ready) return;
    run(undo ? "Undoing conversion" : "Starting conversion", () =>
      change<unknown>((id) => undo
        ? stacks.undoConversion({ change: id, stack: name, revision }, deadline())
        : stacks.startConversion({ change: id, stack: name, revision, manifest: plan!.manifest }, deadline())),
    ).finally(refresh);
  };
  return (
    <Modal
      open
      modalHeading={undo ? `Go back to the old containers of ${name}` : `Convert the existing containers of ${name}`}
      primaryButtonText={undo ? "Go back" : "Convert"}
      secondaryButtonText={error || changed ? "Close" : "Cancel"}
      primaryButtonDisabled={!ready}
      onRequestClose={() => !running && close()}
      onRequestSubmit={submit}
    >
      <div className="stack">
        {error ? (
          <>
            <Notice kind="error" title="Change not confirmed" text={error} />
            <p>Check the current stack and activity before trying again.</p>
          </>
        ) : running ? status : changed ? (
          <Notice kind="warning" title="The stack changed" text="Close this window and review the updated stack." />
        ) : undo ? (
          <p>The old containers return with the current data, including any new writes. Changes to the manifest since conversion are lost.</p>
        ) : (
          <>
            {targets.length > 1 && (
              <Select id="convert-target" labelText="Backup target" value={target || targets[0]} onChange={(event) => {
                setPlan(undefined);
                setProblem("");
                setTarget(event.target.value);
              }}>
                {targets.map((name) => <SelectItem key={name} value={name} text={name} />)}
              </Select>
            )}
            {problem && <Notice kind="error" title="There is no plan" text={problem} />}
            {!plan && !problem && <SkeletonText paragraph lineCount={4} />}
            {plan?.problems.map((reason) => <Notice key={reason} kind="error" title={reason} />)}
            {plan && !plan.problems.length && <PlanDetails stack={name} plan={plan} />}
          </>
        )}
      </div>
    </Modal>
  );
}

function PlanDetails({ stack, plan }: { stack: string; plan: PlanConversionResponse }) {
  const { backedUp, backupSourceBytes, backupTarget, freezeLimit, startTimeout, uncheckedWorkloads } = plan;
  const backup = backedUp.length > 0;
  const command = `fk convert ${stack} --manifest${backupTarget ? " --backup " + backupTarget : ""}`;
  return (
    <>
      <p>The apps stop while new containers take over the same data. Total downtime is unknown. If startup fails, the old containers return. Undo keeps new writes.</p>
      {uncheckedWorkloads.length > 0 && (
        <Notice kind="warning" title="No health check" text={`Test ${uncheckedWorkloads.join(", ")} after conversion. Running alone does not prove the app works.`} />
      )}
      {plan.warnings.map((warning) => <Notice key={warning} kind="warning" title={warning} />)}
      <Facts facts={[
        ["Backup", backup ? `${backedUp.join(", ")} to ${backupTarget || "the target in the manifest"}` : "No backup before conversion"],
        ["Source size", backup && (backupSourceBytes === undefined ? "Unknown" : `${bytes(backupSourceBytes)} allocated`)],
        ["Freeze limit", backup && (freezeLimit ? short(durationMs(freezeLimit)) : "Unknown")],
        ["Startup timeout", startTimeout ? short(durationMs(startTimeout)) : "Unknown"],
      ]} />
      {backup && <p>The backup can differ in size from the source. Check free space at the destination.</p>}
      {(plan.notes.length > 0 || plan.newSecrets.length > 0) && (
        <ul className="notes" aria-label="What changes">
          {plan.notes.map((note) => <li key={note}>{note}</li>)}
          {plan.newSecrets.length > 0 && <li>New secrets include {plan.newSecrets.join(", ")}.</li>}
        </ul>
      )}
      <h3>New manifest</h3>
      <pre className="output" tabIndex={0} aria-label="New manifest">
        {plan.manifest}
      </pre>
      <p>To edit first, save the manifest in a terminal and pass the file with <code>-f</code>.</p>
      <CodeSnippet type="multi" wrapText feedback="Copied" aria-label={`Copy ${command}`}>{command}</CodeSnippet>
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
  if (!conversion) return null;
  if (conversion.state === ConversionState.SUCCEEDED)
    return <Notice kind="success" title="Conversion completed" text="Check the latest workload states and test the apps before removing old containers." />;
  if (conversion.state === ConversionState.UNDONE)
    return <Notice kind="info" title="Conversion undone" text="Check the old containers and verify the current data." />;
  if (conversion.state === ConversionState.FAILED) return <Notice kind="error" title="The conversion failed" text={conversion.error} />;
  return <Notice kind="info" title="Converting the existing containers" text={`${steps[conversion.state] ?? ""} ${conversion.error}`.trim()} />;
}
