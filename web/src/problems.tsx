import { Button } from "@carbon/react";
import { type ReactNode, useEffect, useState } from "react";
import { Link } from "react-router";

import { bonfire } from "./appearance";
import type { StackBackups } from "./gen/firekeeper/v1/backup_pb";
import { Connectivity, Summary, type Workload } from "./gen/firekeeper/v1/common_pb";
import { type Deploy, DeployState } from "./gen/firekeeper/v1/deploy_pb";
import type { Node } from "./gen/firekeeper/v1/node_pb";
import { Text } from "./live";
import { backupsPath } from "./screens/backups";
import { workloadPath } from "./screens/workload";
import { BackupState, broken, failedCheck, logsExplain, NodeState, State, type Tone, WorkloadState } from "./status";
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
  deploys: Deploy[];
  receivedAt: number;
}

export const problemsOf = (cluster: Cluster, old: boolean) => [
  ...nodeProblems(cluster), ...backupProblems(cluster), ...workloadProblems(cluster), ...deploymentProblems(cluster, old),
];

function deploymentProblems({ deploys, workloads, nodes }: Cluster, old: boolean): Problem[] {
  const problems: Problem[] = [];
  const seen = new Set<string>();
  // The controller returns the most recent attempts first.
  for (const { id, workloadId, state } of deploys) {
    if (seen.has(workloadId)) continue;
    seen.add(workloadId);
    if (state !== DeployState.FAILED && state !== DeployState.INTERRUPTED) continue;
    const app = workloads.find((item) => item.id === workloadId);
    if (!app) continue;
    const online = nodes.some((node) => node.name === app.node && node.connectivity === Connectivity.ONLINE);
    const running = !old && online && app.fresh && app.summary === Summary.RUNNING;
    problems.push({
      id: `deploy-${id}`,
      name: `${app.stack}/${app.name}`,
      path: `${workloadPath(app)}?tab=deployments`,
      state: <State tone="warning" text={state === DeployState.FAILED ? "Latest deployment failed" : "Latest deployment interrupted"} />,
      steps: [running ? "App running. Check the build log before retrying." : "Check the app state and the build log before retrying."],
      action: "Review deployment",
    });
  }
  return problems;
}

/** Says first whether something needs a person, then what it is and what to do. `old` is true when the controller did not answer the last request. */
export function Problems({ problems, nodes, old }: { problems: Problem[]; nodes: Node[]; old: boolean }) {
  return (
    <section className={bonfire ? "omens" : "section"}>
      <Verdict problems={problems.length} nodes={nodes} old={old} />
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
  const waiting = nodes.filter(({ connectivity }) => silent.includes(connectivity)).map(({ name }) => name);
  const lost = nodes.some((node) => node.connectivity === Connectivity.UNREACHABLE);
  const trouble = problems > 0 || old || waiting.length > 0;
  const [recovering, setRecovering] = useState(false);

  // Only a screen that witnessed trouble can announce recovery.
  useEffect(() => {
    if (!bonfire) return;
    if (trouble || !nodes.length) {
      setRecovering(trouble && nodes.length > 0);
    } else if (recovering) {
      const timer = setTimeout(() => setRecovering(false), 10_000);
      return () => clearTimeout(timer);
    }
  }, [trouble, nodes.length, recovering]);

  if (problems > 0) {
    const text = problems === 1 ? "1 thing needs you" : `${problems} things need you`;
    return <Banner fire={lost ? "veiled" : "fading"} words="The fire fades" tone="warning" text={text} />;
  }
  if (old) return <Banner fire="veiled" words="Beyond the mist" tone="unknown" text="Nothing needed you at the last answer" />;
  if (!nodes.length) return <Banner fire="empty" words="The hearth awaits" tone="quiet" text="Nothing runs yet" />;
  if (waiting.length) return <Banner fire="veiled" words="The fire flickers" tone="unknown" text={`No news yet from ${waiting.join(", ")}`} />;
  return <Banner fire={recovering ? "rekindled" : "lit"} words="The fire burns" tone="good" text="Nothing needs you" />;
}

const dialogue = {
  lit: "Rest here awhile, Ashen One.",
  fading: "The flame grows faint. I fear something stirs.",
  veiled: "I can no longer sense the distant fires.",
  rekindled: "And so, the embers stir once more.",
  empty: "Even the smallest flame must begin somewhere.",
};

function Banner({ fire, words, tone, text }: { fire: keyof typeof dialogue; words: string; tone: Tone; text: string }) {
  if (!bonfire) return <h2 className="verdict"><State tone={tone} text={text} /></h2>;
  return (
    <div className="banner" data-fire={fire}>
      <p className="banner__words">{words}</p>
      <h2>
        <State tone={tone} text={text} />
      </h2>
      <p className="dialogue" key={fire}>
        <span>Fire Keeper</span>
        “{dialogue[fire]}”
      </p>
    </div>
  );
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
