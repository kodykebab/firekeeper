import {
  Asleep,
  CheckmarkFilled,
  ErrorFilled,
  HelpFilled,
  Information,
  InProgress,
  StopOutline,
  Time,
  WarningAltFilled,
} from "@carbon/icons-react";
import type { ComponentType } from "react";

import { BackupAction, type StackBackups } from "./gen/firekeeper/v1/backup_pb";
import { Connectivity, ObservedState, Summary, type Workload, WorkloadKind } from "./gen/firekeeper/v1/common_pb";
import type { Node } from "./gen/firekeeper/v1/node_pb";
import { JobState } from "./gen/firekeeper/v1/workload_pb";
import { useNow } from "./live";
import { ageAt, localTime, phrase, word } from "./words";

export type Tone = "good" | "warning" | "bad" | "active" | "quiet" | "asleep" | "unknown" | "info";

// Each tone has its own shape, so the color is never the only sign.
const icons: Record<Tone, ComponentType<{ size?: number; className?: string }>> = {
  good: CheckmarkFilled,
  warning: WarningAltFilled,
  bad: ErrorFilled,
  active: InProgress,
  quiet: StopOutline,
  asleep: Asleep,
  unknown: HelpFilled,
  info: Information,
};

export function State({ tone, text, detail, waits }: { tone: Tone; text: string; detail?: string; waits?: boolean }) {
  const Icon = waits ? Time : icons[tone];
  return (
    <span className={`state state--${tone}`}>
      <Icon size={16} className="state__icon" />
      <span>
        <span className="state__text">{text}</span>
        {detail && <span className="state__detail">{detail}</span>}
      </span>
    </span>
  );
}

export const summaryTones: Record<Summary, Tone> = {
  [Summary.UNSPECIFIED]: "unknown",
  [Summary.RUNNING]: "good",
  [Summary.STOPPED]: "quiet",
  [Summary.WORKING]: "active",
  [Summary.WAITING]: "active",
  [Summary.UNHEALTHY]: "warning",
  [Summary.BLOCKED]: "bad",
  [Summary.UNKNOWN]: "unknown",
  [Summary.ASLEEP]: "asleep",
  [Summary.READY]: "good",
  [Summary.FAILED]: "bad",
};

/** A person must look at this workload. */
export const broken = ({ summary }: Workload) => [Summary.BLOCKED, Summary.UNHEALTHY, Summary.FAILED].includes(summary);

/** The logs of a broken container are the first thing to read. One that was never created has none. */
export const logsExplain = (workload: Workload) =>
  broken(workload) && workload.kind === WorkloadKind.CONTAINER && workload.status?.state !== ObservedState.MISSING;

/** An old observation is never shown as the current state. */
export function WorkloadState({ workload, receivedAt }: { workload: Workload; receivedAt: number }) {
  const now = useNow();
  let detail: string | undefined;
  if (!workload.fresh) {
    detail = workload.status
      ? `was ${word(ObservedState, workload.status.state).toLowerCase()} ${ageAt(workload.age, receivedAt, now)}`
      : "never seen";
  } else if (workload.status?.reason) {
    detail = phrase(workload.status.reason);
  } else if (workload.secretChanged) {
    detail = "restart needed, a secret changed";
  }
  const task = workload.status?.task;
  if (workload.summary === Summary.FAILED) detail = task?.last?.problem;
  if (workload.summary === Summary.READY && task?.nextAt) detail = `next run ${localTime(task.nextAt)}`;
  const waits = workload.summary === Summary.WAITING || workload.summary === Summary.READY;
  return <State tone={summaryTones[workload.summary]} waits={waits} text={word(Summary, workload.summary)} detail={detail} />;
}

const connectivityTones: Record<Connectivity, Tone> = {
  [Connectivity.UNSPECIFIED]: "unknown",
  [Connectivity.UNKNOWN]: "unknown",
  [Connectivity.RECOVERING]: "active",
  [Connectivity.ONLINE]: "good",
  [Connectivity.STALE]: "unknown",
  [Connectivity.UNREACHABLE]: "unknown",
  [Connectivity.SLEEPING]: "asleep",
};

export function NodeState({ node, receivedAt }: { node: Node; receivedAt: number }) {
  const now = useNow();
  if (!node.approved) return <State tone="warning" text="Waits for approval" />;
  const online = node.connectivity === Connectivity.ONLINE;
  if (!online && node.refusedMachine) return <State tone="bad" text="Refused" detail="another Tailscale machine" />;
  if (online && !node.ready) return <State tone="warning" text="Online, not ready" detail={node.reasons.map(phrase).join(", ")} />;
  const heard = node.lastHeartbeatAge ? `heard ${ageAt(node.lastHeartbeatAge, receivedAt, now)}` : "not heard since the controller started";
  const detail = node.connectivity === Connectivity.SLEEPING ? `since ${localTime(node.announcedSleepAt)}` : heard;
  return <State tone={connectivityTones[node.connectivity]} text={word(Connectivity, node.connectivity)} detail={online ? undefined : detail} />;
}

const jobTones: Record<JobState, Tone> = {
  [JobState.UNSPECIFIED]: "unknown",
  [JobState.WAITING]: "active",
  [JobState.RUNNING]: "active",
  [JobState.BLOCKED]: "bad",
  [JobState.SUCCEEDED]: "good",
  [JobState.FAILED]: "bad",
  [JobState.SUPERSEDED]: "quiet",
};

export function JobStatus({ state, reason }: { state: JobState; reason: string }) {
  return <State tone={jobTones[state]} waits={state === JobState.WAITING} text={word(JobState, state)} detail={reason || undefined} />;
}

export const failedCheck = ({ check, skipsCheck }: StackBackups) => !!check?.error && !check.noRoom && !skipsCheck;

export function BackupState({ stack }: { stack: StackBackups }) {
  if (stack.running) return <State tone="active" text={`${word(BackupAction, stack.running)} in progress`} />;
  if (!stack.node) return <State tone="quiet" text="The stack is gone, its backups stay" />;
  if (!stack.target) return <State tone="warning" text="Not protected" />;
  if (stack.error) return <State tone="bad" text="Failed" />;
  if (failedCheck(stack)) return <State tone="bad" text="Check failed" />;
  if (stack.backups.length === 0) return <State tone="active" text="Waits for the first backup" waits />;
  return <State tone="good" text="Protected" />;
}
