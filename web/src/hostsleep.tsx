import { Button, TextInput } from "@carbon/react";
import { durationFromMs, durationMs } from "@bufbuild/protobuf/wkt";
import { useState } from "react";

import { change, deadline, nodes } from "./api";
import { Connectivity } from "./gen/firekeeper/v1/common_pb";
import type { HostSleep, Node } from "./gen/firekeeper/v1/node_pb";
import { Confirm, useAction } from "./parts";
import { localTime } from "./words";

const minute = 60_000;

export function hostSleepText({ after, ignored }: HostSleep): string {
  if (!after) return "Never";
  const text = `After ${durationMs(after) / minute} min without use`;
  return ignored.length > 0 ? `${text}, also while these run: ${ignored.join(", ")}` : text;
}

export function wakeTestText({ test }: Pick<HostSleep,"test">): string {
  if (test?.running) return "Runs now";
  if (!test?.at) return "Never";
  if (test.problem) return `Failed ${localTime(test.at)}: ${test.problem}`;
  return `Passed ${localTime(test.at)}, awake after ${((test.took ? durationMs(test.took) : 0) / 1000).toFixed(1)} s`;
}

/** What needs the host now, so a person can see why it does not sleep. */
export function StaysAwake({ sleep }: { sleep: HostSleep }) {
  if (sleep.obstacles.length === 0) return null;
  return (
    <div className="stack">
      <p>The host stays awake because:</p>
      <ul className="reasons">
        {sleep.obstacles.map((obstacle) => (
          <li key={obstacle}>{obstacle}</li>
        ))}
      </ul>
    </div>
  );
}

/** Without a test that passed, the page offers only the test, because a host that does not wake needs a person. */
export function HostSleepActions({ node, sleep, refresh }: { node: Node; sleep: HostSleep; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  if (node.connectivity !== Connectivity.ONLINE) {
    return (
      <>
        <Button size="md" kind="tertiary" disabled={running} onClick={() => run("Wake host", () => change((id) => nodes.wakeHost({ change: id, id: node.id }, deadline())))}>
          Wake host
        </Button>
        {status}
      </>
    );
  }
  const passed = Boolean(sleep.test?.at) && !sleep.test?.problem;
  return (
    <>
      {(passed || sleep.after) && <ChangeHostSleep node={node} sleep={sleep} refresh={refresh} />}
      <Confirm
        label="Test wake"
        title={`Suspend ${node.name} for a test?`}
        confirm="Suspend and wake"
        kind={passed ? "ghost" : "tertiary"}
        disabled={sleep.test?.running}
        action={() => change((id) => nodes.testWake({ change: id, id: node.id }, deadline()))}
        done={refresh}
      >
        <p>The host sleeps for about half a minute, and everything on it stops for that time. A host may sleep only after this test passed.</p>
        <p>If the test fails, the clock of the host wakes it after 3 minutes. If that fails too, somebody must switch it on.</p>
      </Confirm>
    </>
  );
}

function ChangeHostSleep({ node, sleep, refresh }: { node: Node; sleep: HostSleep; refresh: () => void }) {
  const [minutes, setMinutes] = useState(sleep.after ? String(durationMs(sleep.after) / minute) : "");
  const [ignored, setIgnored] = useState(sleep.ignored.join(", "));
  const save = () => {
    const after = Number(minutes);
    if (!(after >= 0)) throw new Error("Enter a number of minutes.");
    const names = ignored.split(",").map((name) => name.trim()).filter(Boolean);
    return change((id) => nodes.setHostSleep({ change: id, id: node.id, after: after ? durationFromMs(Math.round(after * minute)) : undefined, ignored: names }, deadline()));
  };
  return (
    <Confirm label="Host sleep" title={`When ${node.name} sleeps`} confirm="Save" kind="tertiary" action={save} done={refresh}>
      <p>The host sleeps when each app is asleep or stopped and nobody is logged in. A visit to an app wakes it, which takes some seconds.</p>
      <TextInput
        id="sleep-minutes"
        labelText="Minutes without use"
        helperText="Leave it empty to keep the host awake."
        inputMode="decimal"
        value={minutes}
        onChange={(event) => setMinutes(event.target.value)}
      />
      <TextInput
        id="sleep-ignored"
        labelText="Other containers and VMs that may run"
        helperText="Names with commas between them. Every other one keeps the host awake."
        value={ignored}
        onChange={(event) => setIgnored(event.target.value)}
      />
    </Confirm>
  );
}
