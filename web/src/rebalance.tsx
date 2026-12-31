import { Button, Select, SelectItem, TextInput } from "@carbon/react";
import { useEffect, useRef, useState } from "react";
import { MoveState } from "./gen/firekeeper/v1/stack_pb";
import { Notice } from "./live";
import { change, deadline, nodes, metrics, messageOf, stacks } from "./api";
import type { PlanRebalanceResponse } from "./gen/firekeeper/v1/node_pb";
import { Confirm, Section, useAction } from "./parts";
import { bytes } from "./words";

export function Rebalance({ strategy, drain }: { strategy: string; drain?: { node: string; stacks: string[] } }) {
  const [nodeId, setNodeId] = useState("");
  const [finishing, setFinishing] = useState(false);
  const [targets, setTargets] = useState<Record<string, string>>({});
  const [blockers, setBlockers] = useState<string[]>([]);
  const [choice, setChoice] = useState(strategy);
  const [plan, setPlan] = useState<PlanRebalanceResponse>();
  const action = useAction(() => {});
  const [progress, setProgress] = useState("");
  const [problem, setProblem] = useState("");
  const [running, setRunning] = useState(false);
  const active = useRef(false);
  useEffect(
    () => () => {
      active.current = false;
    },
    [],
  );
  const run = async (reviewed: PlanRebalanceResponse) => {
    if (active.current) return;
    active.current = true;
    setRunning(true);
    let current = "";
    let completed = 0;
    try {
      for (const [i, step] of reviewed.steps.entries()) {
        if (!active.current) return;
        current = step.stack;
        setProgress(`Moving ${current} (${i + 1} of ${reviewed.steps.length})`);
        await change((id) => metrics.startRebalanceStep({ change: id, strategy: reviewed.strategy, step, completed: reviewed.steps.slice(0, i) }, deadline()));
        const end = Date.now() + 30 * 60 * 1000;
        while (active.current) {
          const { stack } = await stacks.get({ name: current }, deadline());
          const move = stack?.move;
          if (!stack || !move || move.from !== step.from || move.to !== step.to) throw new Error("Move changed.");
          if (move.state === MoveState.FAILED) throw new Error(move.error || "Move failed.");
          if (move.state === MoveState.SUCCEEDED) {
            if (stack.node !== step.to || stack.revision !== step.revision + 2n) throw new Error("Stack changed.");
            completed++;
            break;
          }
          if (Date.now() > end) throw new Error("The move is still running.");
          await new Promise((resolve) => setTimeout(resolve, 1000));
        }
      }
      if (!active.current) return;
      if (drain) {
        current = "";
        setFinishing(true);
        setProgress("Checking agent and controller before maintenance");
        await change((change) => nodes.finishDrain({ change, nodeId, completed: reviewed.steps }, deadline()));
        setProgress("No managed workloads remain. Maintenance hold confirmed. Update your manifests with the new nodes.");
      } else setProgress("Moves complete. Update your manifests with the new nodes.");
    } catch (error) {
      setProgress("");
      setProblem(
        drain && !current
          ? "Check the node and maintenance hold before continuing. " + messageOf(error)
          : `Stopped at ${current}. ${messageOf(error)} Completed ${completed} of ${reviewed.steps.length}. Later moves have not started. Check the stack before planning again.`,
      );
    } finally {
      active.current = false;
      setFinishing(false);
      setRunning(false);
      setPlan(undefined);
    }
  };
  return (
    <Section title={drain ? "Evacuate " + drain.node : "Rebalance"}>
      <p>Preview moves in order. Each move interrupts service. Previewing makes no changes.</p>
      {drain ? (
        <>
          <p>Leave destinations blank for automatic placement. Check the whole plan before maintenance.</p>
          {drain.stacks.map((stack) => (
            <TextInput
              key={stack}
              id={"destination-" + stack}
              labelText={"Destination for " + stack}
              placeholder="Automatic"
              value={targets[stack] ?? ""}
              disabled={running || action.running}
              onChange={(e) => {
                setTargets({ ...targets, [stack]: e.target.value });
                setPlan(undefined);
              }}
            />
          ))}
        </>
      ) : (
        <Select
          id="plan-strategy"
          labelText="Plan strategy"
          value={choice}
          disabled={action.running || running}
          onChange={(e) => {
            setChoice(e.target.value);
            setPlan(undefined);
          }}
        >
          {["balanced", "spread", "consolidate", "performance"].map((value) => (
            <SelectItem key={value} value={value} text={value} />
          ))}
        </Select>
      )}
      <Button
        size="md"
        disabled={action.running || running}
        onClick={() =>
          action.run("Planning", async () => {
            setProgress("");
            setProblem("");
            setPlan(undefined);
            if (drain) {
              const destinations = Object.fromEntries(Object.entries(targets).filter(([name, value]) => value && drain.stacks.includes(name)));
              const response = await metrics.planDrain({ node: drain.node, destinations }, deadline());
              setNodeId(response.nodeId);
              setBlockers(response.held ? ["Maintenance hold active.", ...response.blockers] : response.blockers);
              setPlan(response.plan);
            } else setPlan(await metrics.planRebalance({ strategy: choice }, deadline()));
          })
        }
      >
        {drain ? "Preview evacuation" : "Preview moves"}
      </Button>
      {action.status}
      {progress && <p role="status">{progress}</p>}
      {problem && <Notice kind="error" title="Rebalance stopped" text={problem} />}
      {running && !finishing && (
        <Button
          kind="tertiary"
          size="md"
          onClick={() => {
            active.current = false;
            setProgress("Sequence stopped. Check the current move on its stack page.");
            setPlan(undefined);
          }}
        >
          Stop after this move
        </Button>
      )}
      {plan && (
        <>
          {blockers.map((reason, i) => (
            <p key={i}>Blocked: {reason}</p>
          ))}
          {plan.steps.length === 0 && <p>No eligible moves.</p>}
          {plan.steps.map((s, i) => (
            <div key={s.stack}>
              <p>
                <strong>
                  {i + 1}. {s.stack} from {s.from} to {s.to}
                </strong>
                . {s.benefit}.
              </p>
              <p>
                Available on {s.from} changes from {bytes(s.sourceBeforeBytes)} to {bytes(s.sourceAfterBytes)}. On {s.to} it changes from{" "}
                {bytes(s.destinationBeforeBytes)} to {bytes(s.destinationAfterBytes)}.
              </p>
              {s.copyBytes > 0n && <p>Estimated copy: {bytes(s.copyBytes)}</p>}
              {s.warnings.map((w, i) => (
                <p key={i}>Warning: {w}</p>
              ))}
            </div>
          ))}
          {!running && (drain ? nodeId && blockers.length === 0 : plan.steps.length > 0) && (
            <Confirm
              label={drain ? "Evacuate node" : "Apply moves"}
              title={drain ? "Evacuate " + drain.node + " and enter maintenance?" : "Apply these moves in order?"}
              confirm={drain ? "Start evacuation" : "Start moves"}
              danger
              action={async () => {
                void run(plan);
              }}
              done={() => {}}
            >
              <p>
                {plan.steps.length > 0 && "Moving " + plan.steps.map((s) => s.stack).join(", ") + " interrupts service. "}
                {drain && "Firekeeper checks the empty node and asks the agent to enter maintenance. "} Leave this page open. Leaving stops later steps. A move
                already started continues.
              </p>
            </Confirm>
          )}
          {plan.skipped.length > 0 && (
            <details>
              <summary>Skipped ({plan.skipped.length})</summary>
              {plan.skipped.map((item, i) => (
                <p key={i}>{item}</p>
              ))}
            </details>
          )}
        </>
      )}
    </Section>
  );
}
