import { Button, Select, SelectItem } from "@carbon/react";
import { useState } from "react";
import { deadline, metrics } from "./api";
import type { PlanRebalanceResponse } from "./gen/firekeeper/v1/node_pb";
import { Section, useAction } from "./parts";
import { bytes } from "./words";

export function Rebalance({ strategy }: { strategy: string }) {
  const [choice, setChoice] = useState(strategy);
  const [plan, setPlan] = useState<PlanRebalanceResponse>();
  const action = useAction(() => {});
  return (
    <Section title="Rebalance">
      <p>Preview moves in order. Each move interrupts service. Previewing makes no changes.</p>
      <Select
        id="plan-strategy"
        labelText="Plan strategy"
        value={choice}
        disabled={action.running}
        onChange={(e) => {
          setChoice(e.target.value);
          setPlan(undefined);
        }}
      >
        {["balanced", "spread", "consolidate", "performance"].map((value) => (
          <SelectItem key={value} value={value} text={value} />
        ))}
      </Select>
      <Button
        size="md"
        disabled={action.running}
        onClick={() =>
          action.run("Planning", async () => {
            setPlan(undefined);
            setPlan(await metrics.planRebalance({ strategy: choice }, deadline()));
          })
        }
      >
        Preview moves
      </Button>
      {action.status}
      {plan && (
        <>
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
