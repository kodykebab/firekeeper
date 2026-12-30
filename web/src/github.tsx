import { PasswordInput } from "@carbon/react";
import { useState } from "react";

import type { GitHubServiceGetResponse } from "./gen/firekeeper/v1/github_pb";
import { deadline, github } from "./api";
import { Notice } from "./live";
import { Confirm, Section } from "./parts";

/** The token for the repositories of the apps, and the switch for the commit statuses. */
export function GitHubToken({ status, refresh }: { status: GitHubServiceGetResponse; refresh: () => void }) {
  const { connected, commitStatuses, statusProblems } = status;
  const actions = (
    <>
      <CommitStatuses enabled={commitStatuses} refresh={refresh} />
      <Forget refresh={refresh} />
    </>
  );
  return (
    <Section title="GitHub" grouped action={connected ? actions : <Connect refresh={refresh} />}>
      <p>
        {connected
          ? "Firekeeper has a token and looks for new commits every minute."
          : "Firekeeper waits at least 10 minutes between checks of public repositories. A token also opens private ones and shortens the wait to one minute."}
      </p>
      {commitStatuses && <p>Commit statuses are on. GitHub shows the result of each deploy next to its commit.</p>}
      {statusProblems.map((problem) => <Notice key={problem} kind="error" title="GitHub does not show the results" text={problem} />)}
    </Section>
  );
}

function CommitStatuses({ enabled, refresh }: { enabled: boolean; refresh: () => void }) {
  const set = (enabled: boolean) => () => github.setCommitStatuses({ enabled }, deadline());
  return enabled ? (
    <Confirm label="Turn commit statuses off" title="Turn commit statuses off?" confirm="Turn off" action={set(false)} done={refresh}>
      <p>GitHub keeps the statuses that it has and gets no new ones.</p>
    </Confirm>
  ) : (
    <Confirm label="Turn commit statuses on" title="Turn commit statuses on?" confirm="Turn on" kind="tertiary" action={set(true)} done={refresh}>
      <p>GitHub then shows the result of each deploy next to its commit and in its pull request. The token needs the permission Commit statuses, read and write.</p>
      <p>Everybody who can see the repository sees the names of the stack and the app. In a private repository, the status also links to the address of the app or its preview.</p>
    </Confirm>
  );
}

function Connect({ refresh }: { refresh: () => void }) {
  const [token, setToken] = useState("");
  return (
    <Confirm
      label="Add token"
      title="Add a token for GitHub"
      confirm="Save"
      kind="tertiary"
      action={() => {
        if (!token) throw new Error("Enter a token.");
        return github.connect({ token }, deadline());
      }}
      done={() => {
        setToken("");
        refresh();
      }}
    >
      <p>Create a fine-grained token in GitHub. Select only your app repositories and grant read access to Contents.</p>
      <p>For pull request tests or previews, grant read access to Pull requests. To wait for workflows, grant read access to Actions.</p>
      <p>To wait for commit statuses, grant read access to Commit statuses. Choose Read and write only to publish results on GitHub.</p>
      <PasswordInput id="github-token" labelText="Token" autoComplete="off" value={token} onChange={(event) => setToken(event.target.value)} />
      <p>Firekeeper reads the repositories and never changes their files.</p>
    </Confirm>
  );
}

function Forget({ refresh }: { refresh: () => void }) {
  return (
    <Confirm label="Remove token" title="Remove the token?" confirm="Remove" danger kind="danger--ghost" action={() => github.disconnect({}, deadline())} done={refresh}>
      <p>Apps from private repositories keep their present version and get no new one.</p>
    </Confirm>
  );
}
