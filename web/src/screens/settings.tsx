import { Button, Modal, PasswordInput, Select, SelectItem, TextInput } from "@carbon/react";
import { useState } from "react";

import { Role } from "../gen/firekeeper/v1/common_pb";
import type { Device, GrantEntry, Secret } from "../gen/firekeeper/v1/identity_pb";
import type { Node } from "../gen/firekeeper/v1/node_pb";
import { change, deadline, identities, ifAllowed, nodes, secrets } from "../api";
import { Loaded, useLive } from "../live";
import { Command, Confirm, Facts, Rows, Screen, Section, useAction } from "../parts";
import { State } from "../status";
import { localTime, word } from "../words";

const load = async () => {
  const [me, deviceList, secretList, nodeList] = await Promise.all([
    identities.whoAmI({}, deadline()),
    ifAllowed(identities.list({}, deadline())),
    ifAllowed(secrets.list({}, deadline())),
    nodes.list({}, deadline()),
  ]);
  return { me, devices: deviceList?.devices, secrets: secretList?.secrets, nodes: nodeList.nodes };
};

export function SettingsScreen() {
  const live = useLive(load);
  return (
    <Screen title="Settings" live={live}>
      <Loaded live={live}>
        {(data) => (
          <>
            {data.devices && <Devices devices={data.devices} mine={data.me.device?.id ?? ""} refresh={live.refresh} />}
            {data.secrets && <Secrets secrets={data.secrets} refresh={live.refresh} />}
            <Snapshots nodes={data.nodes} />
            <Section title="Passkeys">
              <p className="empty">Passkeys need an HTTPS address, which this version does not have yet. The command below opens the UI with the key of the device.</p>
              <Command text="fk ui" />
            </Section>
            <Section title="Versions">
              <Facts
                facts={[
                  ["Controller", data.me.controllerVersion],
                  ["Agents", [...new Set(data.nodes.map((node) => node.agentVersion).filter(Boolean))].join(", ")],
                  ["Cluster", <code>{data.me.authorityId}</code>],
                ]}
              />
              <p>To upgrade the controller and all agents, install the new version of fk on your computer and run this command there.</p>
              <Command text="fk upgrade --packages DIRECTORY" />
            </Section>
          </>
        )}
      </Loaded>
    </Screen>
  );
}

const scopeOf = (grant: GrantEntry) => (grant.node ? ` on node ${grant.node}` : grant.stack ? ` on stack ${grant.stack}` : "");
const roleText = (grant: GrantEntry) => word(Role, grant.role) + scopeOf(grant);

function Devices({ devices, mine, refresh }: { devices: Device[]; mine: string; refresh: () => void }) {
  return (
    <Section title="Devices" action={<InviteDevice refresh={refresh} />}>
      <Rows
        label="Devices"
        rows={devices}
        id={(device) => device.id}
        empty="No devices."
        columns={[
          { title: "Name", cell: (device) => (device.id === mine ? `${device.name} (this device)` : device.name) },
          { title: "State", cell: (device) => (device.approved ? <State tone="good" text="Approved" /> : <State tone="warning" text="Waits for approval" />) },
          { title: "Roles", cell: (device) => <Roles device={device} refresh={refresh} /> },
          { title: "Since", cell: (device) => localTime(device.createdAt) },
          { title: "Actions", cell: (device) => <DeviceActions device={device} refresh={refresh} /> },
        ]}
      />
    </Section>
  );
}

function Roles({ device, refresh }: { device: Device; refresh: () => void }) {
  if (device.grants.length === 0) return "none";
  return (
    <ul className="roles">
      {device.grants.map((grant) => (
        <li key={roleText(grant)}>
          {roleText(grant)}
          <Confirm
            label="Take away"
            title={`Take ${roleText(grant)} from ${device.name}?`}
            confirm="Take away"
            danger
            action={() => change((id) => identities.revokeGrant({ change: id, deviceId: device.id, grant }, deadline()))}
            done={refresh}
          >
            <p>The device keeps its other roles.</p>
          </Confirm>
        </li>
      ))}
    </ul>
  );
}

function DeviceActions({ device, refresh }: { device: Device; refresh: () => void }) {
  return (
    <div className="actions actions--start">
      {device.approved ? (
        <GrantRole device={device} refresh={refresh} />
      ) : (
        <Confirm
          label="Approve"
          title={`Approve ${device.name}?`}
          confirm="They are the same"
          action={() => change((id) => identities.approve({ change: id, id: device.id, fingerprint: device.fingerprint }, deadline()))}
          done={refresh}
        >
          <p>Compare this fingerprint with the one that the device shows.</p>
          <code className="fingerprint">{device.fingerprint}</code>
        </Confirm>
      )}
      <Confirm
        label="Revoke"
        title={`Revoke ${device.name}?`}
        confirm="Revoke"
        danger
        kind="danger--ghost"
        action={() => change((id) => identities.revoke({ change: id, id: device.id }, deadline()))}
        done={refresh}
      >
        <p>The device loses its access at once. It needs a new invitation to come back.</p>
      </Confirm>
    </div>
  );
}

function RoleSelect({ role, choose }: { role: Role; choose: (role: Role) => void }) {
  return (
    <Select id="role" labelText="Role" value={role} onChange={(event) => choose(Number(event.target.value))}>
      <SelectItem value={Role.VIEWER} text="Viewer: sees everything except logs" />
      <SelectItem value={Role.OPERATOR} text="Operator: also starts, stops and connects" />
      <SelectItem value={Role.ADMIN} text="Admin: also changes stacks, nodes and devices" />
    </Select>
  );
}

function GrantRole({ device, refresh }: { device: Device; refresh: () => void }) {
  const [role, setRole] = useState(Role.VIEWER);
  const [scope, setScope] = useState("");
  const [name, setName] = useState("");
  const grant = () => ({ role, node: scope === "node" ? name : "", stack: scope === "stack" ? name : "" });
  return (
    <Confirm
      label="Give role"
      title={`Give ${device.name} a role`}
      confirm="Give role"
      action={() => {
        if (scope && !name) throw new Error(`Enter the name of the ${scope}.`);
        return change((id) => identities.grant({ change: id, deviceId: device.id, grant: grant() }, deadline()));
      }}
      done={refresh}
    >
      <RoleSelect role={role} choose={setRole} />
      <Select id="scope" labelText="Where" value={scope} onChange={(event) => setScope(event.target.value)}>
        <SelectItem value="" text="Everywhere" />
        <SelectItem value="node" text="On one node" />
        <SelectItem value="stack" text="On one stack" />
      </Select>
      {scope && <TextInput id="scope-name" labelText={`Name of the ${scope}`} value={name} onChange={(event) => setName(event.target.value)} />}
    </Confirm>
  );
}

function InviteDevice({ refresh }: { refresh: () => void }) {
  const [open, setOpen] = useState(false);
  const [role, setRole] = useState(Role.VIEWER);
  const [invitation, setInvitation] = useState<{ token: string; until: string }>();
  const { run, running, status } = useAction(refresh);
  const close = () => {
    setOpen(false);
    setInvitation(undefined);
  };
  const invite = () =>
    run("Create invitation", async () => {
      const reply = await change((id) => identities.inviteDevice({ change: id, role }, deadline()));
      setInvitation({ token: reply.token, until: localTime(reply.expiresAt) });
    });
  return (
    <>
      <Button size="md" kind="tertiary" onClick={() => setOpen(true)}>
        Invite device
      </Button>
      {open && (
        <Modal
          open
          modalHeading="Invite a device"
          primaryButtonText={invitation ? "Done" : "Create invitation"}
          secondaryButtonText={invitation ? undefined : "Cancel"}
          primaryButtonDisabled={running}
          onRequestClose={close}
          onRequestSubmit={invitation ? close : invite}
        >
          <div className="stack">
            {invitation ? (
              <>
                <p>Run this command on the device. It works once, until {invitation.until}. Then approve the device here.</p>
                <Command text={`fk device join ${invitation.token}`} />
              </>
            ) : (
              <RoleSelect role={role} choose={setRole} />
            )}
            {status}
          </div>
        </Modal>
      )}
    </>
  );
}

function Secrets({ secrets: list, refresh }: { secrets: Secret[]; refresh: () => void }) {
  return (
    <Section title="Secrets" action={<SetSecret refresh={refresh} />}>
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
    <Section title="Controller snapshots">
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
