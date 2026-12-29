import { Button } from "@carbon/react";
import type { ReactNode } from "react";
import { Link } from "react-router";

import type { StackBackups } from "./gen/firekeeper/v1/backup_pb";
import { Connectivity, Summary, type Workload } from "./gen/firekeeper/v1/common_pb";
import type { Node } from "./gen/firekeeper/v1/node_pb";
import { Text } from "./live";
import { backupsPath } from "./screens/backups";
import { workloadPath } from "./screens/workload";
import { BackupState, broken, failedCheck, logsExplain, NodeState, State, WorkloadState } from "./status";
import { forButtons, sentence } from "./words";

interface Problem {
  id: string;
  name: string;
  path: string;
  state: ReactNode;
  /** What is wrong and what to do next, one text for each cause. */
  steps: string[];
  action: string;
}

interface Cluster {
  nodes: Node[];
  workloads: Workload[];
  backups: StackBackups[];
  receivedAt: number;
  /** True when the controller did not answer the last request. */
  old: boolean;
}

/** Says first whether something needs a person, then what it is and what to do. */
export function Problems(cluster: Cluster) {
  const problems = [...nodeProblems(cluster), ...backupProblems(cluster), ...workloadProblems(cluster)];
  return (
    <section className="section">
      <h2 className="verdict">
        <Verdict problems={problems.length} nodes={cluster.nodes} old={cluster.old} />
      </h2>
      {problems.length > 0 && (
        <ul className="problems">
          {problems.map(({ id, name, path, state, steps, action }) => (
            <li key={id}>
              <Link to={path}>{name}</Link>
              {state}
              <div className="problems__steps">
                {steps.map((step) => (
                  <p key={step}>
                    <Text text={step} />
                  </p>
                ))}
              </div>
              <Button as={Link} to={path} kind="ghost" size="md" aria-label={`${action}: ${name}`}>
                {action}
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

const silent = [Connectivity.UNKNOWN, Connectivity.STALE, Connectivity.RECOVERING];

/** Says that all is well only when every node answered. */
function Verdict({ problems, nodes, old }: { problems: number; nodes: Node[]; old: boolean }) {
  if (problems > 0) return <State tone="warning" text={problems === 1 ? "1 thing needs you" : `${problems} things need you`} />;
  if (old) return <State tone="unknown" text="Nothing needed you at the last answer" />;
  if (nodes.length === 0) return <State tone="quiet" text="Nothing runs yet" />;
  const waiting = nodes.filter(({ connectivity }) => silent.includes(connectivity)).map(({ name }) => name);
  if (waiting.length > 0) return <State tone="unknown" text={`No news yet from ${waiting.join(", ")}`} />;
  return <State tone="good" text="Nothing needs you" />;
}

function nodeProblems({ nodes, receivedAt }: Cluster): Problem[] {
  return nodes
    .map((node) => ({
      id: node.id,
      name: node.name,
      path: `/nodes/${node.name}`,
      state: <NodeState node={node} receivedAt={receivedAt} />,
      steps: nodeSteps(node),
      action: "Open node",
    }))
    .filter(({ steps }) => steps.length > 0);
}

function nodeSteps(node: Node): string[] {
  if (!node.approved) return ["Compare the fingerprint, then approve the node."];
  const steps = [];
  if (node.refusedMachine) steps.push("Another machine used the key of this node. If you moved the node, approve it again. If not, remove it.");
  if (node.connectivity === Connectivity.UNREACHABLE) steps.push("Its workloads can still run, but nobody knows their state. Check its power and its network.");
  if (node.reasons.includes("RECOVERY_HOLD")) steps.push("The controller came back from a snapshot. Choose which version to keep.");
  else if (node.connectivity === Connectivity.ONLINE && !node.ready) steps.push("The node accepts no work until this is solved.");
  return steps;
}

function backupProblems({ backups }: Cluster): Problem[] {
  return backups
    .filter((stack) => stack.error || failedCheck(stack))
    .map((stack) => ({
      id: `backups-${stack.stack}`,
      name: `Backups of ${stack.stack}`,
      path: backupsPath(stack.stack),
      state: <BackupState stack={stack} />,
      steps: [sentence(stack.error || stack.check!.error)],
      action: "Open backups",
    }));
}

function workloadProblems({ workloads, receivedAt }: Cluster): Problem[] {
  return workloads
    .map((workload) => ({
      id: workload.id,
      name: `${workload.stack}/${workload.name}`,
      path: workloadPath(workload),
      state: <WorkloadState workload={workload} receivedAt={receivedAt} />,
      steps: workloadSteps(workload),
      action: logsExplain(workload) ? "Read the logs" : "Open workload",
    }))
    .filter(({ steps }) => steps.length > 0);
}

function workloadSteps(workload: Workload): string[] {
  const steps = [];
  if (workload.summary === Summary.BLOCKED) steps.push(`${sentence(workload.status?.detail ?? "")} ${forButtons(workload.advice)}`.trim() || "Read its logs.");
  else if (workload.summary === Summary.UNHEALTHY) steps.push("Its health check fails. Read its logs.");
  else if (broken(workload)) steps.push("Its last run failed. Read its logs.");
  if (workload.secretChanged) steps.push("A secret changed. Restart the workload to use the new value.");
  if (workload.warning) steps.push(workload.warning);
  return steps;
}
