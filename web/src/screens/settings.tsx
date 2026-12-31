import { Button, PasswordInput, TextInput } from "@carbon/react";
import { useEffect, useState } from "react";

import { bonfire, switchAppearance } from "../appearance";
import type { Secret, WhoAmIResponse } from "../gen/firekeeper/v1/identity_pb";
import type { Node } from "../gen/firekeeper/v1/node_pb";
import { access, change, channels, cloudflare, deadline, github, identities, ifAllowed, metrics, nodes, secrets, tailnet } from "../api";
import { Channels } from "../channels";
import { CloudflareAccount } from "../cloudflare";
import { Devices } from "../devices";
import { GitHubToken } from "../github";
import { Loaded, useLive } from "../live";
import { Command, Confirm, Facts, Rows, Screen, Section } from "../parts";
import { onTailnet, signOut } from "../session";
import { Shells } from "../shells";
import { State } from "../status";
import { Suggestions } from "../suggestions";
import { RemoteAccess } from "../tailnet";
import { localTime } from "../words";

const load = async () => {
  const [me, deviceList, secretList, connection, account, repositories, channelList, shells, suggestions, nodeList] = await Promise.all([
    identities.whoAmI({}, deadline()),
    ifAllowed(identities.list({}, deadline())),
    ifAllowed(secrets.list({}, deadline())),
    ifAllowed(tailnet.get({}, deadline())),
    ifAllowed(cloudflare.get({}, deadline())),
    ifAllowed(github.get({}, deadline())),
    ifAllowed(channels.listChannels({}, deadline())),
    ifAllowed(access.getShellsAllowed({}, deadline())),
    ifAllowed(metrics.getMemorySuggestions({}, deadline())),
    nodes.list({}, deadline()),
  ]);
  return { me, devices: deviceList?.devices, secrets: secretList?.secrets, tailnet: connection?.tailnet, cloudflare: account?.cloudflare, github: repositories, channels: channelList, shells, suggestions, nodes: nodeList.nodes };
};

export function SettingsScreen() {
  const live = useLive(load);
  return (
    <Screen title="Settings" live={live} action={onTailnet && <SignOut />}>
      <Loaded live={live}>{(data) => <Groups data={data} refresh={live.refresh} />}</Loaded>
    </Screen>
  );
}

function Groups({ data, refresh }: { data: Awaited<ReturnType<typeof load>>; refresh: () => void }) {
  // The browser looks for the group in the address before the data is here.
  useEffect(() => document.getElementById(location.hash.slice(1))?.scrollIntoView(), []);
  const groups = [
    {
      title: "Access",
      sections: [
        data.devices && <Devices key="devices" devices={data.devices} mine={data.me.device?.id ?? ""} refresh={refresh} />,
        data.tailnet && <RemoteAccess key="tailnet" status={data.tailnet} refresh={refresh} />,
      ],
    },
    {
      title: "Connections",
      sections: [
        data.channels && <Channels key="channels" channels={data.channels.channels} supportsFilters={data.channels.supportsFilters} refresh={refresh} />,
        data.cloudflare && <CloudflareAccount key="cloudflare" status={data.cloudflare} refresh={refresh} />,
        data.github && <GitHubToken key="github" status={data.github} refresh={refresh} />,
        data.devices && <Prometheus key="prometheus" />,
      ],
    },
    {
      title: "Workloads",
      sections: [
        data.secrets && <Secrets key="secrets" secrets={data.secrets} refresh={refresh} />,
        data.shells && <Shells key="shells" allowed={data.shells.allowed} refresh={refresh} />,
        data.suggestions && <Suggestions key={`suggestions-${data.suggestions.marginPercent}`} margin={data.suggestions.marginPercent} memory={data.suggestions.suggestions} refresh={refresh} />,
      ],
    },
    { title: "Appearance", sections: [<Appearance key="appearance" />] },
    { title: "Controller", sections: [<Snapshots key="snapshots" nodes={data.nodes} />, <Versions key="versions" me={data.me} nodes={data.nodes} />] },
  ].filter(({ sections }) => sections.some(Boolean));
  return (
    <>
      {groups.length > 1 && (
        <nav className="jumps" aria-label="Groups of settings">
          {groups.map(({ title }) => (
            <a key={title} href={`#${title.toLowerCase()}`}>
              {title}
            </a>
          ))}
        </nav>
      )}
      {groups.map(({ title, sections }) => (
        <section key={title} id={title.toLowerCase()} className="group">
          <h2>{title}</h2>
          {sections}
        </section>
      ))}
    </>
  );
}

function Appearance() {
  const next = bonfire ? "Carbon" : "Bonfire";
  return (
    <Section
      title={bonfire ? "Bonfire" : "Carbon"}
      grouped
      action={
        <Confirm
          label={"Switch to " + next}
          title={"Switch to " + next + "?"}
          confirm="Switch and reload"
          kind="tertiary"
          action={switchAppearance}
          done={() => location.reload()}
        >
          <p>This reloads the current page. Save any edits before switching.</p>
        </Confirm>
      }
    >
      <p>
        {bonfire ? "Bonfire shows cluster health in an animated shrine." : "IBM Carbon follows your light or dark system theme."}{" "}
        {onTailnet ? "This browser remembers the choice." : "This computer remembers the choice the next time you run fk ui."}
      </p>
    </Section>
  );
}

function SignOut() {
  return (
    <Button size="md" kind="ghost" onClick={signOut}>
      Sign out
    </Button>
  );
}

function Secrets({ secrets: list, refresh }: { secrets: Secret[]; refresh: () => void }) {
  return (
    <Section title="Secrets" grouped action={<SetSecret refresh={refresh} />}>
      <Rows
        label="Secrets"
        rows={list}
        id={(secret) => secret.name}
        empty="No secrets. A manifest refers to a secret by its name."
        columns={[
          { title: "Name", cell: (secret) => <code>{secret.name}</code> },
          { title: "Version", cell: (secret) => String(secret.version) },
          { title: "Changed", cell: (secret) => localTime(secret.updatedAt) },
          {
            title: "Actions",
            cell: (secret) => (
              <div className="actions actions--start">
                <SetSecret name={secret.name} refresh={refresh} />
                <Confirm
                  label="Remove"
                  title={`Remove ${secret.name}?`}
                  confirm="Remove"
                  danger
                  kind="danger--ghost"
                  action={() => change((id) => secrets.remove({ change: id, name: secret.name }, deadline()))}
                  done={refresh}
                >
                  <p>Nobody can read the value again. A secret that a stack uses cannot be removed.</p>
                </Confirm>
              </div>
            ),
          },
        ]}
      />
    </Section>
  );
}

function SetSecret({ name: fixed, refresh }: { name?: string; refresh: () => void }) {
  const [name, setName] = useState(fixed ?? "");
  const [value, setValue] = useState("");
  return (
    <Confirm
      label={fixed ? "Change" : "Add secret"}
      title={fixed ? `Change ${fixed}` : "Add a secret"}
      confirm="Save"
      kind={fixed ? "ghost" : "tertiary"}
      action={() => {
        if (!name || !value) throw new Error("Enter a name and a value.");
        return change((id) => secrets.set({ change: id, name, value: new TextEncoder().encode(value) }, deadline()));
      }}
      done={() => {
        setValue("");
        refresh();
      }}
    >
      {!fixed && <TextInput id="secret-name" labelText="Name" value={name} onChange={(event) => setName(event.target.value)} />}
      <PasswordInput id="secret-value" labelText="Value" autoComplete="off" value={value} onChange={(event) => setValue(event.target.value)} />
      <p>The UI cannot show the value later. Running workloads get it when they restart.</p>
    </Confirm>
  );
}

function Snapshots({ nodes }: { nodes: Node[] }) {
  return (
    <Section title="Snapshots" grouped>
      <Rows
        label="Controller snapshots"
        rows={nodes.filter((node) => node.approved)}
        id={(node) => node.id}
        empty="No node keeps a snapshot yet."
        columns={[
          { title: "Node", cell: (node) => node.name },
          { title: "Newest", cell: (node) => (node.snapshotAt ? localTime(node.snapshotAt) : <State tone="warning" text="None" />) },
        ]}
      />
      <p>To bring back a lost controller, run these commands in a terminal. The second one asks for the recovery key.</p>
      <Command text="sudo firekeeper-agent snapshot export controller.age" />
      <Command text="sudo fk controller restore controller.age" />
    </Section>
  );
}

function Prometheus() {
  return (
    <Section title="Prometheus" grouped>
      <p>This command gives Prometheus its own key for the metrics and prints the lines for its configuration. Prometheus then appears under Devices, where you can revoke it.</p>
      <Command text="fk prometheus DIRECTORY" />
    </Section>
  );
}

function Versions({ me, nodes }: { me: WhoAmIResponse; nodes: Node[] }) {
  return (
    <Section title="Versions" grouped>
      <Facts
        facts={[
          ["Controller", me.controllerVersion],
          ["Agents", [...new Set(nodes.map((node) => node.agentVersion).filter(Boolean))].join(", ")],
          ["Cluster", <code>{me.authorityId}</code>],
        ]}
      />
      <p>To upgrade the controller and all agents, install the new version of fk on your computer and run this command there.</p>
      <Command text="fk upgrade" />
    </Section>
  );
}
