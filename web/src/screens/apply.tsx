import { Button, Checkbox } from "@carbon/react";
import { useEffect, useState } from "react";
import { Link, useLocation, useSearchParams } from "react-router";

import { type ApplyResponse, PlannedChange, type PlannedWorkload, type StackPlan } from "../gen/firekeeper/v1/stack_pb";
import { change, deadline, discovery, messageOf, metrics, stacks } from "../api";
import { Notice } from "../live";
import { Rows, Screen, Section, useAction } from "../parts";
import { word } from "../words";
import { Editor } from "./editor";
import { type ComposeSource, ImportCompose } from "./import";

const example = `apiVersion: firekeeper/v1
kind: Stack
name: notes
workloads:
  web:
    container:
      image: docker.io/library/nginx:1.29
      memory: 128Mi
      ports:
        - { container: 80, host: 8080 }
    health: { http: { port: 80, path: / } }
`;

/** A plan belongs to one text. Every edit makes it invalid. */
interface Plan {
  stacks: StackPlan[];
  text: string;
  pull: boolean;
}

export default function ApplyScreen() {
  const [params] = useSearchParams();
  const stack = params.get("stack");
  const workload = params.get("workload");
  const kind = Number(params.get("suggestion"));
  if (stack && workload && kind) return <ReviewSuggestion key={params.toString()} stack={stack} workload={workload} kind={kind} />;
  return <ManifestScreen />;
}

function ReviewSuggestion({ stack, workload, kind }: { stack: string; workload: string; kind: number }) {
  const [draft, setDraft] = useState<{ manifest: string; setting: string; reason: string; plan: StackPlan }>();
  const [problem, setProblem] = useState("");
  const [result, setResult] = useState<ApplyResponse>();
  const { run, running, status } = useAction(() => {});
  useEffect(() => {
    let current = true;
    const load = async () => {
      const review = await metrics.reviewInsight({ stack, workload, kind }, deadline());
      const { stacks: plans } = await stacks.plan({ manifest: review.manifest }, deadline());
      if (plans.length !== 1 || plans[0].stack !== stack || plans[0].revision !== review.revision)
        throw new Error("Stack changed. Review its suggestions again.");
      if (current) setDraft({ ...review, plan: plans[0] });
    };
    load().catch((error) => {
      if (current) setProblem(messageOf(error));
    });
    return () => {
      current = false;
    };
  }, [stack, workload, kind]);
  return (
    <Screen title={`Review ${stack}/${workload}`} action={<Link to="/resources">Resources</Link>}>
      {problem ? (
        <Notice kind="error" title="Cannot review this suggestion" text={problem} />
      ) : draft ? (
        <>
          <p>{draft.reason}</p>
          <p>
            Suggested setting: <code>{draft.setting}</code>
          </p>
          <StackPlanView plan={draft.plan} />
          {result ? (
            <Applied result={result} />
          ) : (
            <Button
              size="md"
              disabled={running}
              onClick={() =>
                run("Applying", async () => {
                  setResult(
                    await change((id) =>
                      stacks.apply(
                        { change: id, manifest: draft.manifest, revisions: { [stack]: draft.plan.revision }, nodes: { [stack]: draft.plan.node } },
                        deadline(),
                      ),
                    ),
                  );
                })
              }
            >
              Apply suggestion
            </Button>
          )}
          {status}
        </>
      ) : (
        <p>Checking the current suggestion…</p>
      )}
    </Screen>
  );
}

function ManifestScreen() {
  const [parameters] = useSearchParams();
  const compose = (useLocation().state as { compose?: ComposeSource } | null)?.compose;
  const stack = parameters.get("stack");
  const adopted = parameters.getAll("adopt").join(" ");
  const [start, setStart] = useState<string>();
  const [loadError, setLoadError] = useState("");
  const [notes, setNotes] = useState<string[]>([]);
  useEffect(() => {
    setStart(stack || adopted ? undefined : example);
    setNotes([]);
    const load = () => (adopted ? discovery.draftTakeover({ ids: adopted.split(" ") }, deadline()) : stacks.export({ name: stack! }, deadline()));
    if (stack || adopted) load().then((reply) => setStart(reply.manifest), (error) => setLoadError(messageOf(error)));
  }, [stack, adopted]);
  return (
    <Screen
      title={adopted ? "Manage existing containers" : stack ? `Edit ${stack}` : "Apply manifest"}
      action={
        !adopted &&
        !stack && (
          <ImportCompose
            source={compose}
            done={({ manifest, notes }) => {
              setStart(manifest);
              setNotes(notes);
            }}
          />
        )
      }
    >
      {adopted && <p>Firekeeper controls these containers as they are and creates no new ones. You can change the names. When you remove the stack, the containers stay.</p>}
      {loadError && <Notice kind="error" title="Cannot load the manifest" text={loadError} />}
      {notes.length > 0 && (
        <Section title="What differs from the compose file">
          <ul className="notes">
            {notes.map((note) => (
              <li key={note}>{note}</li>
            ))}
          </ul>
        </Section>
      )}
      {start !== undefined && <PlanAndApply key={start} start={start} />}
    </Screen>
  );
}

function PlanAndApply({ start }: { start: string }) {
  const [text, setText] = useState(start);
  const [pull, setPull] = useState(false);
  const [plan, setPlan] = useState<Plan>();
  const [result, setResult] = useState<ApplyResponse>();
  const { run, running, status } = useAction(() => {});
  const current = plan?.text === text && plan.pull === pull ? plan : undefined;
  const changes = current?.stacks.some((stack) => stack.changesBackup || stack.changesLinks || stack.changesPreviews || stack.changesPlacement || stack.changesReplacement || stack.workloads.some(changesSomething));
  const makePlan = () =>
    run("Plan", async () => {
      setResult(undefined);
      setPlan({ stacks: (await stacks.plan({ manifest: text, pull }, deadline())).stacks, text, pull });
    });
  const apply = (current: Plan) =>
    run("Apply", async () => {
      const revisions = Object.fromEntries(current.stacks.map((stack) => [stack.stack, stack.revision]));
      const nodes = Object.fromEntries(current.stacks.map((stack) => [stack.stack, stack.node]));
      setResult(await change((id) => stacks.apply({ change: id, manifest: current.text, pull: current.pull, revisions, nodes }, deadline())));
      setPlan(undefined);
    });
  return (
    <>
      <Editor start={start} change={setText} />
      <Checkbox id="pull" labelText="Look for newer images of the same tags" checked={pull} onChange={(_, { checked }) => setPull(checked)} />
      <div className="actions actions--start">
        <Button size="md" kind={changes ? "tertiary" : "primary"} disabled={running || !text.trim()} onClick={makePlan}>
          Show plan
        </Button>
        {current && changes && (
          <Button size="md" disabled={running} onClick={() => apply(current)}>
            Apply this plan
          </Button>
        )}
      </div>
      {status}
      {plan && !current && <Notice kind="info" title="The manifest changed" text="Show the plan again before you apply it." />}
      {current?.stacks.map((stack) => <StackPlanView key={stack.stack} plan={stack} />)}
      {result && <Applied result={result} />}
    </>
  );
}

const changesSomething = (workload: PlannedWorkload) => workload.change === PlannedChange.CREATE || workload.change === PlannedChange.UPDATE;

function StackPlanView({ plan }: { plan: StackPlan }) {
  return (
    <Section title={`${plan.stack} on ${plan.node}`}>
      {plan.warnings.map((warning) => (
        <Notice key={warning} kind="warning" title="Warning" text={warning} />
      ))}
      {plan.placement && <p>Firekeeper chose {plan.node}: {plan.placement}.</p>}
      {plan.changesLinks && <p>The links of the stack change. No container is replaced for that.</p>}
      {plan.changesPreviews && <p>The previews of the stack change. Its own containers stay.</p>}
      {plan.alternatives.length > 0 && <details><summary>Compare nodes</summary><ul>{plan.alternatives.map((reason) => <li key={reason}>{reason}</li>)}</ul></details>}
      {plan.changesPlacement && <p>The placement rules change. Existing workloads stay on their node.</p>}
      {plan.changesReplacement && <p>What happens after the loss of the node changes. The containers stay.</p>}
      {plan.changesBackup && <p>The backups of the stack change. No container is replaced for that.</p>}
      <Rows
        label={`Plan of ${plan.stack}`}
        rows={plan.workloads}
        id={(workload) => workload.name}
        empty="No workloads."
        columns={[
          { title: "Workload", cell: (workload) => workload.name },
          { title: "Change", cell: changeText },
          { title: "Fields", cell: (workload) => <ChangedFields workload={workload} /> },
        ]}
      />
    </Section>
  );
}

/** The names of the variables show what a file takes back that somebody changed in the web UI. */
function ChangedFields({ workload }: { workload: PlannedWorkload }) {
  const variables: [string, string[]][] = [
    ["Adds", workload.addedVariables],
    ["Changes", workload.changedVariables],
    ["Removes", workload.removedVariables],
  ];
  return (
    <>
      {workload.fields.join(", ") || "-"}
      {variables.map(
        ([verb, names]) =>
          names.length > 0 && (
            <div key={verb}>
              {verb} the variables {names.join(", ")}
            </div>
          ),
      )}
    </>
  );
}

function changeText(workload: PlannedWorkload): string {
  if (workload.change === PlannedChange.NONE) return "No change";
  if (workload.change === PlannedChange.NOT_IN_MANIFEST) return "Not in the manifest, stays as it is";
  return word(PlannedChange, workload.change) + (workload.replacesContainer ? ", needs a new container" : "");
}

function jobsText(count: number): string {
  if (count === 0) return "The change needs no job.";
  return `${count} ${count === 1 ? "job follows" : "jobs follow"} the change.`;
}

function Applied({ result }: { result: ApplyResponse }) {
  return (
    <>
      <Notice kind="success" title="Saved" text={jobsText(result.jobIds.length)} />
      {result.offlineNodes.length > 0 && <Notice kind="info" title={`${result.offlineNodes.join(", ")} is offline`} text="The change waits until the node connects." />}
      {result.jobIds.length > 0 && <Link to="/activity">Follow the jobs</Link>}
    </>
  );
}
