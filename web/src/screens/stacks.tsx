import { Button } from "@carbon/react";
import { Link } from "react-router";

import { Summary } from "../gen/firekeeper/v1/common_pb";
import type { Stack } from "../gen/firekeeper/v1/stack_pb";
import { deadline, stacks } from "../api";
import { bonfire } from "../appearance";
import { Inventory } from "../inventory";
import { Loaded, useLive } from "../live";
import { Rows, Screen } from "../parts";
import { State, summaryTones } from "../status";
import { word } from "../words";

const load = async () => (await stacks.list({}, deadline())).stacks;

// The first one that a workload has is the state of the stack.
const worstFirst = [Summary.BLOCKED, Summary.FAILED, Summary.UNHEALTHY, Summary.UNKNOWN, Summary.WAITING, Summary.WORKING, Summary.RUNNING, Summary.READY, Summary.ASLEEP, Summary.STOPPED];

export function StackHealth({ stack }: { stack: Stack }) {
  const count = (summary: Summary) => stack.workloads.filter((workload) => workload.summary === summary).length;
  const present = worstFirst.filter((summary) => count(summary) > 0);
  if (present.length === 0) return <State tone="quiet" text="Empty" />;
  const detail = present.map((summary) => `${count(summary)} ${word(Summary, summary).toLowerCase()}`).join(", ");
  return <State tone={summaryTones[present[0]]} text={word(Summary, present[0])} detail={detail} />;
}

export function StacksScreen() {
  const live = useLive(load);
  return (
    <Screen
      title="Stacks"
      scene="menu"
      live={live}
      action={
        <>
          <Button as={Link} to="/idle" size="md" kind="ghost">
            Idle workloads
          </Button>
          <Button as={Link} to="/apply" size="md" kind="tertiary">
            Apply manifest
          </Button>
          <Button as={Link} to="/new" size="md">
            New app
          </Button>
        </>
      }
    >
      <Loaded live={live}>
        {(list) => bonfire && list.length > 0 ? (
          <Inventory stacks={list} receivedAt={live.receivedAt} />
        ) : (
          <Rows
            label="Stacks"
            rows={list}
            id={(stack) => stack.name}
            empty="No stacks yet. A manifest describes a stack and its workloads."
            columns={[
              { title: "Name", cell: (stack) => <Link to={`/stacks/${stack.name}`}>{stack.name}</Link> },
              { title: "State", cell: (stack) => <StackHealth stack={stack} /> },
              { title: "Node", cell: (stack) => <Link to={`/nodes/${stack.node}`}>{stack.node}</Link> },
              { title: "Revision", cell: (stack) => String(stack.revision) },
            ]}
          />
        )}
      </Loaded>
    </Screen>
  );
}
