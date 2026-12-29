import { PasswordInput } from "@carbon/react";
import { useState } from "react";

import { deadline, github } from "./api";
import { Confirm, Section } from "./parts";

/** The token that reads the private repositories of the apps. */
export function GitHubToken({ connected, refresh }: { connected: boolean; refresh: () => void }) {
  return (
    <Section title="GitHub" grouped action={connected ? <Forget refresh={refresh} /> : <Connect refresh={refresh} />}>
      <p>
        {connected
          ? "Firekeeper has a token and looks for new commits every minute."
          : "Firekeeper reads public repositories every 10 minutes. A token also opens private ones, and new commits arrive within a minute."}
      </p>
    </Section>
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
      <p>Create a fine-grained token in the developer settings of GitHub. Select only the repositories of your apps, with the permission Contents, read-only.</p>
      <PasswordInput id="github-token" labelText="Token" autoComplete="off" value={token} onChange={(event) => setToken(event.target.value)} />
      <p>Firekeeper reads the repositories and never changes them.</p>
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
