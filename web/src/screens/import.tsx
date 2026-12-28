import { Select, SelectItem, TextArea, TextInput } from "@carbon/react";
import { useState } from "react";

import { change, deadline, nodes, secrets, stacks } from "../api";
import { useLive } from "../live";
import { Confirm } from "../parts";

export interface Imported {
  manifest: string;
  notes: string[];
}

export function ImportCompose({ done }: { done: (imported: Imported) => void }) {
  const live = useLive(async () => (await nodes.list({}, deadline())).nodes.map(({ name }) => name));
  const names = live.data ?? [];
  const [compose, setCompose] = useState("");
  const [variables, setVariables] = useState("");
  const [stack, setStack] = useState("");
  const [chosen, setChosen] = useState("");
  const node = chosen || names[0] || "";
  const convert = async () => {
    const draft = await stacks.draftImport({ compose, variables, node, stack }, deadline());
    const saved = (await secrets.list({}, deadline())).secrets.map(({ name }) => name);
    for (const [name, value] of Object.entries(draft.secrets)) {
      if (!saved.includes(name)) await change((id) => secrets.set({ change: id, name, value: new TextEncoder().encode(value) }, deadline()));
    }
    const kept = Object.keys(draft.secrets).filter((name) => saved.includes(name));
    done({ manifest: draft.manifest, notes: [...draft.notes, ...kept.map((name) => `the secret ${name} exists already and keeps its value`)] });
  };
  return (
    <Confirm label="Import a compose file" title="Import a compose file" confirm="Import" disabled={!node} action={convert} done={() => {}}>
      <p>This writes a manifest for you to check, and starts nothing. Values that look like passwords become secrets.</p>
      <TextArea id="import-compose" labelText="Compose file" rows={8} value={compose} onChange={(event) => setCompose(event.target.value)} />
      <TextArea id="import-variables" labelText="Content of .env (optional)" rows={3} value={variables} onChange={(event) => setVariables(event.target.value)} />
      <TextInput id="import-stack" labelText="Stack (optional)" helperText="Without it, the stack gets the name in the file." value={stack} onChange={(event) => setStack(event.target.value)} />
      <Select id="import-node" labelText="Node" value={node} onChange={(event) => setChosen(event.target.value)}>
        {names.map((name) => (
          <SelectItem key={name} value={name} text={name} />
        ))}
      </Select>
    </Confirm>
  );
}
