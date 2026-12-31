import { Select, SelectItem, TextInput, Button } from "@carbon/react";
import { DataBase, ChartNetwork, Layers, VirtualMachine, DataBackup, Application } from "@carbon/icons-react";
import { Link, useSearchParams } from "react-router";
import { useState } from "react";

import { deadline, metrics } from "../api";
import { bonfire } from "../appearance";
import type { MapItem, ListTopologyResponse } from "../gen/firekeeper/v1/node_pb";
import { Loaded, useLive } from "../live";
import { Screen } from "../parts";
import { bytes } from "../words";
import "./topology.scss";

const layers = {
  physical: "Physical infrastructure",
  dependencies: "App dependencies",
  network: "Network connections",
  storage: "Storage and backups",
  health: "Resource health",
};

export function TopologyScreen() {
  const [params, set] = useSearchParams();
  const view = params.get("view") || "physical";
  const focus = params.get("focus") || "";
  const live = useLive(() => metrics.listTopology({ view }, deadline()), view);
  return (
    <Screen title="Topology" scene="menu" live={live}>
      <Loaded live={live}>
        {(graph) => <Explorer key={view + ":" + focus} graph={graph} view={view} focus={focus} choose={(focus, layer = view) => set({ view: layer, focus })} />}
      </Loaded>
    </Screen>
  );
}

const perPage = 5;

function Explorer({ graph, view, focus, choose }: { graph: ListTopologyResponse; view: string; focus: string; choose: (id: string, layer?: string) => void }) {
  const [query, search] = useState("");
  const [page, turn] = useState(0);
  const items = new Map(graph.items.map((i) => [i.id, i]));
  const selected = items.get(focus) ?? graph.items[0];
  const edges = graph.connections.filter((e) => e.source === selected?.id || e.target === selected?.id);
  const last = Math.max(0, Math.ceil(edges.length / perPage) - 1);
  const start = Math.min(page, last) * perPage;
  const visible = edges.slice(start, start + perPage);
  const matches = graph.items.filter((i) => (i.kind + " " + i.name).toLowerCase().includes(query.trim().toLowerCase()));
  return (
    <>
      <div className="map-tools">
        <Select id="map-view" labelText="Map view" value={view} onChange={(e) => choose(new URLSearchParams(window.location.search).get("focus") ?? selected?.id ?? "", e.target.value)}>
          {Object.entries(layers).map(([v, label]) => (
            <SelectItem key={v} value={v} text={label} />
          ))}
        </Select>
        <TextInput id="map-search" type="search" labelText="Find an item" placeholder="Name or type" value={query} onChange={(e) => search(e.target.value)} />
        <Select
          id="map-focus"
          labelText={`Explore · ${matches.length}`}
          value={matches.includes(selected) ? selected.id : ""}
          onChange={(e) => choose(e.target.value)}
          disabled={!matches.length}
        >
          <SelectItem value="" text={matches.length ? "Select an item" : "No matches"} disabled />
          {matches.map((i) => (
            <SelectItem key={i.id} value={i.id} text={i.kind + " · " + i.name} />
          ))}
        </Select>
      </div>
      {query && matches.length > 0 && (
        <div className="map-results">
          {matches.slice(0, 6).map((i) => (
            <Button size="sm" kind="ghost" key={i.id} onClick={() => choose(i.id)}>
              {i.kind} · {i.name}
            </Button>
          ))}
        </div>
      )}
      {!selected ? (
        <p>No visible items in this view.</p>
      ) : (
        <>
          {focus && !items.has(focus) && <p>The selected item is unavailable here. Showing {selected.name}.</p>}
          <div className={bonfire ? "topology atlas" : "topology"}>
            <div className="map-board" aria-label="Connections" role="group">
              {bonfire && (
                <svg viewBox="0 0 800 500" preserveAspectRatio="xMidYMid slice" aria-hidden="true" className="map-land">
                  {Array.from({ length: 15 }, (_, i) => (
                    <path
                      key={i}
                      transform={`translate(310 200) scale(${0.36 + i * 0.09}) translate(-310 -200)`}
                      d="M -35 150 Q 100 -80 230 37 T 402 21 Q 538 -77 560 56 T 668 170 C 810 158 756 314 634 261 S 562 469 422 393 Q 334 336 250 410 T 76 364 Q 43 318 63 257 T -35 150Z"
                    />
                  ))}
                </svg>
              )}
              <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
                {visible.map((_, i) => {
                  const y = (100 * (i + 0.5)) / visible.length;
                  return <path key={i} vectorEffect="non-scaling-stroke" d={bonfire ? `M 21 50 Q 43 ${y + 9} 79 ${y}` : `M 21 50 H 50 V ${y} H 79`} />;
                })}
              </svg>
              <div className="map-point map-center">
                <Glyph item={selected} />
                <strong>{selected.name}</strong>
                <span>
                  {selected.kind} · {selected.state || "selected"}
                </span>
              </div>
              {visible.map((edge, i) => {
                const out = edge.source === selected.id;
                const other = items.get(out ? edge.target : edge.source)!;
                return (
                  <button
                    className="map-point"
                    key={other.id + i}
                    style={{ top: `${(100 * (i + 0.5)) / visible.length}%` }}
                    onClick={() => choose(other.id)}
                    title={`${other.name} · ${other.kind}`}
                  >
                    <span>
                      {out ? "→" : "←"} {edge.relation}
                    </span>
                    <strong>{other.name}</strong>
                    <span>
                      {other.kind}
                      {other.state && " · " + other.state}
                    </span>
                  </button>
                );
              })}
              {!visible.length && <p className="map-none">No visible connections</p>}
            </div>
            <aside className="map-detail" aria-label="Selected item">
              <div>
                <p>
                  {selected.kind} · {edges.length} connections
                </p>
                <h2>{selected.name}</h2>
              </div>
              {selected.state && <strong>{selected.state}</strong>}
              {selected.detail && <p>{selected.detail}</p>}
              {selected.memoryBytes > 0n && (
                <p>
                  {selected.kind === "host" ? "Capacity" : "Memory"} · {bytes(selected.memoryBytes)}
                </p>
              )}
              {view === "health" && selected.kind === "host" && (
                <p>
                  {selected.cpuPercent === undefined ? "CPU unavailable" : `CPU ${Math.round(selected.cpuPercent)}%`} ·{" "}
                  {selected.usedBytes === undefined ? "Memory unavailable" : bytes(selected.usedBytes) + " used"}
                </p>
              )}
              <MapActions item={selected} />
              {last > 0 && (
                <div className="map-pages">
                  <p>
                    {start + 1}–{start + visible.length} of {edges.length}
                  </p>
                  <Button size="sm" kind="ghost" disabled={!start} onClick={() => turn(Math.min(page, last) - 1)}>
                    Previous
                  </Button>
                  <Button size="sm" kind="ghost" disabled={page >= last} onClick={() => turn(page + 1)}>
                    Next
                  </Button>
                </div>
              )}
            </aside>
          </div>
        </>
      )}
    </>
  );
}

function Glyph({ item }: { item: MapItem }) {
  const Icon =
    item.kind === "host"
      ? VirtualMachine
      : item.kind === "database" || item.kind === "volume"
        ? DataBase
        : item.kind === "stack"
          ? Layers
          : item.kind === "backup"
            ? DataBackup
            : item.workloadId
              ? Application
              : ChartNetwork;
  return <Icon size={32} />;
}

function MapActions({ item }: { item: MapItem }) {
  if (item.kind === "host")
    return (
      <>
        <Link to={`/nodes/${item.name}`}>Node actions</Link>
        <Link to={`/nodes/${item.name}?tab=metrics`}>Node metrics</Link>
        <Link to="/resources">Compare resources</Link>
      </>
    );
  if (item.workloadId) {
    const path = "/workloads/" + item.workloadId;
    return (
      <>
        <Link to={path}>Workload actions</Link>
        <Link to={path + "?tab=metrics"}>View metrics</Link>
        {item.kind !== "VM" && <Link to={path + "?tab=logs"}>Read logs</Link>}
      </>
    );
  }
  if (item.kind === "backup") return <Link to="/backups">Review backups</Link>;
  if (item.stack)
    return (
      <>
        <Link to={`/stacks/${item.stack}`}>Stack details</Link>
        <Link to={`/backups/${item.stack}`}>Recovery points</Link>
        {item.kind === "volume" && <Link to="/storage">Volume usage</Link>}
      </>
    );
  return <Link to="/settings">Connection settings</Link>;
}
