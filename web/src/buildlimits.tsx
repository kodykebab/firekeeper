import { TextInput } from "@carbon/react";
import { durationFromMs, durationMs } from "@bufbuild/protobuf/wkt";
import { useState } from "react";

import { change, deadline, nodes } from "./api";
import type { BuildLimits, Node } from "./gen/firekeeper/v1/node_pb";
import { Confirm } from "./parts";
import { bytes } from "./words";

const minute = 60_000;
const minutesOf = (limits: BuildLimits) => (limits.time ? durationMs(limits.time) / minute : 0);
const mebibytesOf = (limits: BuildLimits) => Number(limits.memoryBytes >> 20n);

/** What one build of `fk deploy` may use on the node. */
export function buildLimitsText({ buildLimits, defaultBuildLimits }: Node): string {
  if (!buildLimits || !defaultBuildLimits) return "";
  const same = minutesOf(buildLimits) === minutesOf(defaultBuildLimits) && buildLimits.memoryBytes === defaultBuildLimits.memoryBytes;
  return `At most ${Number(minutesOf(buildLimits).toFixed(1))} min and ${bytes(buildLimits.memoryBytes)}${same ? " (default)" : ""}`;
}

/** An empty field means the default, so the form needs no reset. */
export function ChangeBuildLimits({ node, limits, defaults, refresh }: { node: Node; limits: BuildLimits; defaults: BuildLimits; refresh: () => void }) {
  const startOf = (value: number, usual: number) => (value === usual ? "" : String(value));
  const [minutes, setMinutes] = useState(startOf(minutesOf(limits), minutesOf(defaults)));
  const [mebibytes, setMebibytes] = useState(startOf(mebibytesOf(limits), mebibytesOf(defaults)));
  const save = () => {
    const [time, memory] = [Number(minutes), Number(mebibytes)];
    if (!(time >= 0) || !Number.isInteger(memory) || memory < 0) throw new Error("Enter whole MiB and a number of minutes.");
    return change((id) => nodes.setBuildLimits({ change: id, id: node.id, time: durationFromMs(Math.round(time * minute)), memoryBytes: BigInt(memory) << 20n }, deadline()));
  };
  return (
    <Confirm label="Build limits" title={`Limits for builds on ${node.name}`} confirm="Save" kind="tertiary" action={save} done={refresh}>
      <p>They hold for the next build of an app on this node. Leave a field empty for the default.</p>
      <TextInput
        id="build-minutes"
        labelText="Longest build in minutes"
        inputMode="decimal"
        placeholder={String(minutesOf(defaults))}
        value={minutes}
        onChange={(event) => setMinutes(event.target.value)}
      />
      <TextInput
        id="build-memory"
        labelText="Memory of a build in MiB"
        inputMode="numeric"
        placeholder={String(mebibytesOf(defaults))}
        value={mebibytes}
        onChange={(event) => setMebibytes(event.target.value)}
      />
    </Confirm>
  );
}
