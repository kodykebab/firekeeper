import { Checkbox, TextInput } from "@carbon/react";
import { useState } from "react";

import { Confirm } from "../parts";

const empty = { repository: "", name: "", memory: "256Mi", port: "" };

/** Writes the manifest of an app from a repository. The user checks and applies it. */
export function NewApp({ done }: { done: (manifest: string) => void }) {
  const [app, setApp] = useState(empty);
  const [buildpacks, setBuildpacks] = useState(false);
  const field = (id: keyof typeof empty) => ({ id: `app-${id}`, value: app[id], onChange: (event: { target: { value: string } }) => setApp({ ...app, [id]: event.target.value }) });
  const write = async () => {
    if (!app.repository || !app.name) throw new Error("Enter a repository and a name.");
    done(manifestOf(app, buildpacks));
  };
  return (
    <Confirm label="App from GitHub" title="Deploy an app from GitHub" confirm="Write manifest" action={write} done={() => {}}>
      <p>This writes a manifest for you to check, and starts nothing. After you apply it, Firekeeper deploys each new commit.</p>
      <TextInput {...field("repository")} labelText="Repository" placeholder="owner/name" />
      <TextInput {...field("name")} labelText="Name of the app" helperText="Lowercase letters, digits and hyphens." />
      <TextInput {...field("memory")} labelText="Memory limit" />
      <TextInput {...field("port")} labelText="Port (optional)" helperText="The app counts as healthy when this port answers." />
      <Checkbox id="app-buildpacks" labelText="The repository has no Dockerfile" checked={buildpacks} onChange={(_, { checked }) => setBuildpacks(checked)} />
    </Confirm>
  );
}

function manifestOf(app: typeof empty, buildpacks: boolean): string {
  const lines = [
    "apiVersion: firekeeper/v1",
    "kind: Stack",
    `name: ${app.name}`,
    "workloads:",
    "  web:",
    "    container:",
    `      build: { github: ${app.repository}${buildpacks ? ", buildpacks: true" : ""} }`,
    `      memory: ${app.memory}`,
  ];
  if (buildpacks && app.port) lines.push(`      env: { PORT: "${app.port}" }`);
  if (app.port) lines.push(`    health: { tcp: ${app.port} }`);
  return lines.join("\n") + "\n";
}
