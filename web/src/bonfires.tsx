import { useState } from "react";
import { Link } from "react-router";

import embers from "./art/fire-embers.webp";
import fog from "./art/fire-fog.webp";
import lit from "./art/fire-lit.webp";
import out from "./art/fire-out.webp";
import { Connectivity } from "./gen/firekeeper/v1/common_pb";
import type { Node } from "./gen/firekeeper/v1/node_pb";
import { Facts } from "./parts";
import { NodeState } from "./status";
import { bytes, localTime } from "./words";

/** Every node is a fire. A silent node can still run, so it is in fog and not out. */
function fireOf(node: Node): { picture: string; words: string } {
  if (!node.approved) return { picture: out, words: "Not lit yet. It waits for your approval." };
  if (node.connectivity === Connectivity.ONLINE) return { picture: lit, words: "The fire burns." };
  if (node.connectivity === Connectivity.SLEEPING) return { picture: embers, words: "Only embers. The host sleeps." };
  return { picture: fog, words: "Fog. The fire may still burn behind it." };
}

export function Fire({ node }: { node: Node }) {
  const { picture, words } = fireOf(node);
  return (
    <figure className="fire">
      <img src={picture} alt="" />
      <figcaption>{words}</figcaption>
    </figure>
  );
}

/** The nodes. The one under the pointer or the focus shows its fire beside the list. */
export function Bonfires({ nodes, receivedAt }: { nodes: Node[]; receivedAt: number }) {
  const [seen, setSeen] = useState("");
  const chosen = nodes.find(({ id }) => id === seen) ?? nodes[0];
  return (
    <div className="bonfires">
      <ul className="board bonfires__list" aria-label="Nodes">
        {nodes.map((node) => (
          <li key={node.id}>
            <Link
              className={node === chosen ? "slot slot--wide slot--chosen" : "slot slot--wide"}
              to={`/nodes/${node.name}`}
              onPointerEnter={() => setSeen(node.id)}
              onFocus={() => setSeen(node.id)}
            >
              <img className="slot__fire" src={fireOf(node).picture} alt="" />
              <span>
                <span className="slot__name">{node.name}</span>
                <NodeState node={node} receivedAt={receivedAt} />
              </span>
            </Link>
          </li>
        ))}
      </ul>
      <div className="board bonfires__view">
        <h2>{chosen.name}</h2>
        <Fire node={chosen} />
        <Facts
          facts={[
            ["Memory", chosen.memoryBytes ? bytes(chosen.memoryBytes) : ""],
            ["System", chosen.operatingSystem],
            ["Agent", chosen.agentVersion],
            ["Controller snapshot", chosen.snapshotAt ? localTime(chosen.snapshotAt) : ""],
          ]}
        />
      </div>
    </div>
  );
}
