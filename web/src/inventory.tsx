import { useState } from "react";
import { Link } from "react-router";

import { Summary, type Workload } from "./gen/firekeeper/v1/common_pb";
import type { Stack } from "./gen/firekeeper/v1/stack_pb";
import { ItemPicture, itemOf } from "./items";
import { Facts } from "./parts";
import { StackHealth } from "./screens/stacks";
import { workloadPath } from "./screens/workload";
import { broken, State, summaryTones, WorkloadState } from "./status";
import { bytes, forButtons, sentence, word } from "./words";

/** The stacks and their workloads. The item under the pointer or the focus shows its details beside the list. */
export function Inventory({ stacks, receivedAt }: { stacks: Stack[]; receivedAt: number }) {
  const [seen, setSeen] = useState("");
  const all = stacks.flatMap((stack) => stack.workloads);
  const chosen = all.find(({ id }) => id === seen) ?? all.find(broken) ?? all[0];
  return (
    <div className="inventory">
      <div className="board inventory__shelves">
        {stacks.map((stack) => (
          <section key={stack.name} className="shelf" aria-label={`Stack ${stack.name}`}>
            <div className="shelf__header">
              <h2>
                <Link to={`/stacks/${stack.name}`}>{stack.name}</Link>
              </h2>
              <StackHealth stack={stack} />
            </div>
            <ul className="shelf__items">
              {stack.workloads.map((workload) => (
                <li key={workload.id}>
                  <Link
                    className={workload === chosen ? "slot slot--chosen" : "slot"}
                    to={workloadPath(workload)}
                    onPointerEnter={() => setSeen(workload.id)}
                    onFocus={() => setSeen(workload.id)}
                  >
                    <ItemPicture workload={workload} />
                    <span className="slot__name">{workload.name}</span>
                    {workload.summary === Summary.RUNNING ? (
                      <span className="hidden">Running</span>
                    ) : (
                      <State tone={summaryTones[workload.summary]} text={word(Summary, workload.summary)} />
                    )}
                  </Link>
                </li>
              ))}
            </ul>
          </section>
        ))}
      </div>
      {chosen && <Details workload={chosen} receivedAt={receivedAt} />}
    </div>
  );
}

/** The page of the workload says the same, so a phone does not show these two boards. */
function Details({ workload, receivedAt }: { workload: Workload; receivedAt: number }) {
  const { kind, tale } = itemOf(workload);
  return (
    <>
      <div className="board inventory__item">
        <h2>{`${workload.stack}/${workload.name}`}</h2>
        <ItemPicture workload={workload} />
        <div className="lines">
          <p>{kind}</p>
          {broken(workload) && workload.status?.detail && <p>{sentence(workload.status.detail)}</p>}
          {workload.advice && <p>{forButtons(workload.advice)}</p>}
          {!broken(workload) && <p className="tale">{tale}</p>}
        </div>
      </div>
      <div className="board inventory__data">
        <h2>Workload data</h2>
        <Facts
          narrow
          facts={[
            ["State", <WorkloadState workload={workload} receivedAt={receivedAt} />],
            ["Node", workload.node],
            ["Memory limit", workload.memoryBytes ? bytes(workload.memoryBytes) : ""],
            ["Address", (workload.publicUrl || workload.url).replace(/^https?:\/\//, "")],
            ["Schedule", workload.task && (workload.task.schedule || "Only on request")],
            ["Image", workload.image.replace(/@sha256:.*/, "")],
          ]}
        />
      </div>
    </>
  );
}
