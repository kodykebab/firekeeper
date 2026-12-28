import { Select, SelectItem } from "@carbon/react";
import { useState } from "react";

import { type Move, MoveState, type Stack } from "../gen/firekeeper/v1/stack_pb";
import { change, deadline, nodes, stacks } from "../api";
import { Loaded, Notice, useLive } from "../live";
import { Confirm, Rows } from "../parts";

const isOpen = (move?: Move) => move !== undefined && move.state !== MoveState.SUCCEEDED && move.state !== MoveState.FAILED;

export function MoveStack({ stack, refresh }: { stack: Stack; refresh: () => void }) {
  const live = useLive(async () => (await nodes.list({}, deadline())).nodes.map(({ name }) => name));
  const others = (live.data ?? []).filter((name) => name !== stack.node);
  const [chosen, setChosen] = useState("");
  const node = chosen || others[0] || "";
  if (others.length === 0) return null;
  return (
    <Confirm
      label="Move stack"
      title={`Move ${stack.name} to another node`}
      confirm="Move"
      disabled={isOpen(stack.move)}
      action={() => change((id) => stacks.startMove({ change: id, stack: stack.name, node, revision: stack.revision }, deadline()))}
      done={refresh}
    >
      <p>The apps stop while their data moves. They return to {stack.node} when the move fails. The old data stays there.</p>
      <Select id="move-node" labelText="New node" value={node} onChange={(event) => setChosen(event.target.value)}>
        {others.map((name) => (
          <SelectItem key={name} value={name} text={name} />
        ))}
      </Select>
      <MovePlan key={node} stack={stack.name} node={node} />
    </Confirm>
  );
}

function MovePlan({ stack, node }: { stack: string; node: string }) {
  const live = useLive(() => stacks.planMove({ stack, node }, deadline()));
  return (
    <Loaded live={live}>
      {({ volumes, warnings }) => (
        <>
          {volumes.length > 0 && (
            <Rows
              label="New places"
              rows={volumes}
              id={(volume) => volume.name}
              empty=""
              columns={[
                { title: "Volume", cell: (volume) => volume.name },
                { title: "New directory", cell: (volume) => <code>{volume.directory}</code> },
              ]}
            />
          )}
          {warnings.map((warning) => (
            <Notice key={warning} kind="warning" title={warning} />
          ))}
        </>
      )}
    </Loaded>
  );
}

const steps: Partial<Record<MoveState, (move: Move) => string>> = {
  [MoveState.BACKING_UP]: ({ from }) => `Firekeeper makes a backup. The apps still run on ${from}.`,
  [MoveState.STOPPING]: ({ from }) => `The apps stop on ${from}.`,
  [MoveState.COPYING]: () => "The data is on its way.",
  [MoveState.STARTING]: ({ to }) => `The apps start on ${to}.`,
  [MoveState.RETURNING]: ({ from, error }) => `The apps do not work there, so they return to ${from}. ${error}`,
};

export function MoveNotice({ move }: { move?: Move }) {
  if (!move || move.state === MoveState.SUCCEEDED) return null;
  if (move.state === MoveState.FAILED) return <Notice kind="error" title={`The move to ${move.to} failed`} text={move.error} />;
  return <Notice kind="info" title={`Moving from ${move.from} to ${move.to}`} text={steps[move.state]?.(move)} />;
}
