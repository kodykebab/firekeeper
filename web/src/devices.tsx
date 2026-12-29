import { Select, SelectItem, TextInput } from "@carbon/react";
import { useState } from "react";

import { change, deadline, identities } from "./api";
import { Role } from "./gen/firekeeper/v1/common_pb";
import type { Device, GrantEntry } from "./gen/firekeeper/v1/identity_pb";
import { InviteDevice, RoleSelect } from "./invite";
import { Confirm, Rows, Section } from "./parts";
import { State } from "./status";
import { localTime, word } from "./words";

const scopeOf = (grant: GrantEntry) => (grant.node ? ` on node ${grant.node}` : grant.stack ? ` on stack ${grant.stack}` : "");
const roleText = (grant: GrantEntry) => word(Role, grant.role) + scopeOf(grant);

/** The devices that may use the cluster, and what each one may do. */
export function Devices({ devices, mine, refresh }: { devices: Device[]; mine: string; refresh: () => void }) {
  return (
    <Section title="Devices" grouped action={<InviteDevice refresh={refresh} />}>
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
