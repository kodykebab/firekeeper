import { Button } from "@carbon/react";
import { Link } from "react-router";

import { Summary } from "../gen/firekeeper/v1/common_pb";
import type { Stack } from "../gen/firekeeper/v1/stack_pb";
import { deadline, stacks } from "../api";
import { Loaded, useLive } from "../live";
import { Rows, Screen } from "../parts";
import { State, summaryTones } from "../status";
import { word } from "../words";

const load = async () => (await stacks.list({}, deadline())).stacks;

// The first one that a workload has is the state of the stack.
const worstFirst = [Summary.BLOCKED, Summary.FAILED, Summary.UNHEALTHY, Summary.UNKNOWN, Summary.WAITING, Summary.WORKING, Summary.RUNNING, Summary.READY, Summary.ASLEEP, Summary.STOPPED];

export function StackHealth({ stack }: { stack: Stack }) {
  const worst = worstFirst.find((summary) => stack.workloads.some((workload) => workload.summary === summary));
  if (worst === undefined) return <State tone="quiet" text="Empty" />;
  const count = stack.workloads.filter((workload) => workload.summary === worst).length;
  return <State tone={summaryTones[worst]} text={word(Summary, worst)} detail={`${count} of ${stack.workloads.length}`} />;
}

export function StacksScreen() {
  const live = useLive(load);
  return (
    <Screen
      title="Stacks"
      live={live}
      action={
        <Button as={Link} to="/apply" size="md">
          Apply manifest
        </Button>
      }
    >
      <Loaded live={live}>
        {(list) => (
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
