import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { ReactNode } from "react";
import { Link } from "react-router";

import { deadline, ifAllowed, metrics } from "./api";
import ember from "./art/ember.webp";
import stone from "./art/stone.webp";
import { Resolution } from "./gen/firekeeper/v1/node_pb";
import { useLive } from "./live";
import { bytes } from "./words";

const names = ["cpu.user", "cpu.system", "memory.used", "memory.total", "disk.free", "disk.total"];

/** The last sample of the past minute. A node that sleeps or does not answer has none, and does not count. */
async function use(node: string) {
  const now = Date.now();
  const request = { node, metrics: names, from: timestampFromMs(now - 60_000), to: timestampFromMs(now), resolution: Resolution.TEN_SECONDS };
  const reply = await ifAllowed(metrics.query(request, deadline()));
  // A node has one series for each disk, such as disk.free:/srv.
  const sum = (name: string) =>
    (reply?.series ?? [])
      .filter(({ metric }) => metric.split(":")[0] === name)
      .map(({ points }) => points.findLast(({ value }) => value !== undefined)?.value)
      .reduce<number | undefined>((total, value) => (value === undefined ? total : (total ?? 0) + value), undefined);
  return { cpu: sum("cpu.user"), system: sum("cpu.system"), used: sum("memory.used"), memory: sum("memory.total"), free: sum("disk.free"), disk: sum("disk.total") };
}

/** How much of all nodes that answer is in use. */
export function Hud({ nodes, well }: { nodes: string[]; well: boolean }) {
  const live = useLive(() => Promise.all(nodes.map(use)), nodes.join(" "));
  const all = live.data ?? [];
  const total = (values: (number | undefined)[]) => values.reduce<number>((sum, value) => sum + (value ?? 0), 0);
  const withMemory = all.filter(({ used, memory }) => used !== undefined && memory);
  const withDisk = all.filter(({ free, disk }) => free !== undefined && disk);
  const withCpu = all.filter(({ cpu }) => cpu !== undefined);
  const memory = total(withMemory.map((node) => node.memory));
  const used = total(withMemory.map((node) => node.used));
  const disk = total(withDisk.map((node) => node.disk));
  const full = disk - total(withDisk.map((node) => node.free));
  const cpu = total(withCpu.map((node) => (node.cpu ?? 0) + (node.system ?? 0))) / withCpu.length;
  return (
    <div className="hud">
      <img src={well ? ember : stone} alt="" />
      <dl>
        {memory > 0 && <Bar name="Memory" share={used / memory} text={`${bytes(used)} of ${bytes(memory)}`} />}
        {withCpu.length > 0 && <Bar name="CPU" share={cpu / 100} text={`${Math.round(cpu)}%`} />}
        {disk > 0 && <Bar name="Disk" share={full / disk} text={`${bytes(full)} of ${bytes(disk)}`} />}
      </dl>
    </div>
  );
}

function Bar({ name, share, text }: { name: string; share: number; text: string }) {
  return (
    <div className={`bar bar--${name.toLowerCase()}`}>
      <dt><Link to={name === "Disk" ? "/storage" : "/resources"}>{name}</Link></dt>
      <dd className="bar__track" aria-hidden="true">
        <span style={{ inlineSize: `${Math.min(100, share * 100)}%` }} />
      </dd>
      <dd>{text}</dd>
    </div>
  );
}

/** A slot of the overview that leads to one of the main screens. */
export function Shortcut({ to, picture, title, children }: { to: string; picture: string; title: string; children?: ReactNode }) {
  return (
    <Link className="shortcut" to={to}>
      <span className="shortcut__box">
        <img src={picture} alt="" />
        <span className="shortcut__count">{children}</span>
      </span>
      {title}
    </Link>
  );
}
