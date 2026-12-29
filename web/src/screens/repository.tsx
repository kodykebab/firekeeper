import { Button, InlineLoading } from "@carbon/react";
import { useState } from "react";

import type { Workload } from "../gen/firekeeper/v1/common_pb";
import type { Commit } from "../gen/firekeeper/v1/deploy_pb";
import { change, deadline, deploys } from "../api";
import { Facts, useAction } from "../parts";
import { State } from "../status";
import { localTime } from "../words";

/** The repository of an app, and what happened to its newest commit. */
export function Repository({ workload, commit, refresh }: { workload: Workload; commit: Commit; refresh: () => void }) {
  const [log, setLog] = useState<string>();
  const { run, running, status } = useAction(refresh);
  const address = `https://github.com/${commit.repository}`;
  const build = () => run("Build", () => change((id) => deploys.buildCommit({ change: id, workloadId: workload.id }, deadline())));
  const read = () => run("Show log", async () => setLog(new TextDecoder().decode((await deploys.getCommitLog({ workloadId: workload.id }, deadline())).log)));
  return (
    <>
      <Facts
        facts={[
          ["Repository", <a href={address} target="_blank" rel="noreferrer">{commit.repository}</a>],
          ["Branch", !commit.pullRequest && (commit.branch || "The default one")],
          ["Pull request", !!commit.pullRequest && <a href={`${address}/pull/${commit.pullRequest}`} target="_blank" rel="noreferrer">{`#${commit.pullRequest}`}</a>],
          ["Directory", commit.directory],
          ["Commit", commit.id && <a href={`${address}/commit/${commit.id}`} target="_blank" rel="noreferrer">{commit.id.slice(0, 7)}</a>],
          ["State", <CommitState commit={commit} />],
          ["Next try", commit.retryAt && localTime(commit.retryAt)],
        ]}
      />
      <div className="actions actions--start">
        <Button size="md" kind="tertiary" disabled={!!running || commit.building} onClick={build}>
          Build the newest commit
        </Button>
        {commit.id && (
          <Button size="md" kind="ghost" disabled={!!running} onClick={read}>
            Show build log
          </Button>
        )}
      </div>
      {status}
      {log !== undefined && (
        <pre className="output output--logs" tabIndex={0} aria-label="Build log">
          {log || "The last build wrote no log."}
        </pre>
      )}
    </>
  );
}

function CommitState({ commit }: { commit: Commit }) {
  if (commit.building) return <InlineLoading description="Building the newest commit…" />;
  if (commit.problem) return <State tone="warning" text={commit.problem} />;
  if (!commit.id) return "Waits for the first build";
  return <State tone="good" text={`Deployed ${localTime(commit.triedAt)}`} />;
}
