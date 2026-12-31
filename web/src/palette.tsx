import { Modal, TextInput } from "@carbon/react";
import { useEffect, useState } from "react";
import { useNavigate } from "react-router";
import { deadline, nodes, stacks, messageOf } from "./api";
import { useLive } from "./live";

interface Destination {
  title: string;
  to: string;
  group: string;
}

const load = async () => {
  const [hosts, apps] = await Promise.all([nodes.list({}, deadline()), stacks.list({}, deadline())]);
  return [
    ...hosts.nodes.map((n) => ({ title: n.name, to: "/nodes/" + encodeURIComponent(n.name), group: "Node" })),
    ...apps.stacks.flatMap((s) => [
      { title: s.name, to: "/stacks/" + encodeURIComponent(s.name), group: "Stack" },
      ...s.workloads.map((w) => ({ title: s.name + "/" + w.name, to: "/workloads/" + encodeURIComponent(w.id), group: "Workload" })),
    ]),
  ];
};

export function Palette({ pages, close }: { pages: Destination[]; close: (restoreFocus: boolean) => void }) {
  const live = useLive(load);
  const [query, search] = useState("");
  const [index, select] = useState(0);
  const navigate = useNavigate();
  const matches = [
    ...pages,
    { title: "New app", group: "Create", to: "/new" },
    { title: "Apply manifest", group: "Create", to: "/apply" },
    { title: "Unfinished jobs", group: "Activity", to: "/activity?jobs=unfinished" },
    { title: "Discovered workloads", group: "Nodes", to: "/discovered" },
    { title: "Idle workloads", group: "Stacks", to: "/idle" },
    ...(live.data ?? []),
  ]
    .filter((d) => (d.group + " " + d.title).toLowerCase().includes(query.trim().toLowerCase()))
    .slice(0, 24);
  const current = Math.min(index, matches.length - 1);
  useEffect(() => {
    document.getElementById("destination-" + current)?.scrollIntoView({ block: "nearest" });
  }, [current, query]);
  function go(d: Destination) {
    close(false);
    navigate(d.to);
  }
  return (
    <Modal open passiveModal modalHeading="Go to" selectorPrimaryFocus="#jump" onRequestClose={() => close(true)}>
      <TextInput
        id="jump"
        labelText="Find a page, node, stack or workload"
        autoComplete="off"
        role="combobox"
        aria-autocomplete="list"
        aria-controls="destinations"
        aria-expanded={true}
        aria-activedescendant={current < 0 ? undefined : "destination-" + current}
        value={query}
        onChange={(e) => {
          search(e.target.value);
          select(0);
        }}
        onKeyDown={(e) => {
          if (!matches.length || e.nativeEvent.isComposing) return;
          if (e.key === "Enter") {
            e.preventDefault();
            e.stopPropagation();
            go(matches[current]);
          }
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            select((current + (e.key === "ArrowUp" ? -1 : 1) + matches.length) % matches.length);
          }
        }}
      />
      <p className="jump-hint">Use the arrow keys and Enter to open. Esc closes search.</p>
      {live.error !== undefined ? (
        <p role="alert">Cluster search unavailable. {messageOf(live.error)}</p>
      ) : !live.data ? (
        <p role="status">Loading cluster…</p>
      ) : !matches.length ? (
        <p role="status">No results. Try a shorter name.</p>
      ) : null}
      <ul className="destinations" id="destinations" role="listbox" aria-label="Destinations">
        {matches.map((d, i) => (
          <li key={d.to} role="option" aria-selected={current === i} id={"destination-" + i} onClick={() => go(d)}>
            <span>{d.title}</span>
            <small>{d.group}</small>
          </li>
        ))}
      </ul>
    </Modal>
  );
}
