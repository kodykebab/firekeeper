import { Button, Modal, Select, SelectItem } from "@carbon/react";
import { useState } from "react";
import { encode } from "uqr";

import { change, deadline, identities } from "./api";
import { Role } from "./gen/firekeeper/v1/common_pb";
import type { InviteDeviceResponse } from "./gen/firekeeper/v1/identity_pb";
import { Command, useAction } from "./parts";
import { localTime } from "./words";

export function RoleSelect({ role, choose }: { role: Role; choose: (role: Role) => void }) {
  return (
    <Select id="role" labelText="Role" value={role} onChange={(event) => choose(Number(event.target.value))}>
      <SelectItem value={Role.VIEWER} text="Viewer: sees everything except logs" />
      <SelectItem value={Role.OPERATOR} text="Operator: also starts, stops and connects" />
      <SelectItem value={Role.ADMIN} text="Admin: also changes stacks, nodes and devices" />
    </Select>
  );
}

export function InviteDevice({ refresh }: { refresh: () => void }) {
  const [open, setOpen] = useState(false);
  const [role, setRole] = useState(Role.VIEWER);
  const [invitation, setInvitation] = useState<InviteDeviceResponse>();
  const { run, running, status } = useAction(refresh);
  const close = () => {
    setOpen(false);
    setInvitation(undefined);
  };
  const invite = () =>
    run("Create invitation", async () => setInvitation(await change((id) => identities.inviteDevice({ change: id, role }, deadline()))));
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
            {invitation ? <Invitation invitation={invitation} /> : <RoleSelect role={role} choose={setRole} />}
            {status}
          </div>
        </Modal>
      )}
    </>
  );
}

function Invitation({ invitation }: { invitation: InviteDeviceResponse }) {
  return (
    <>
      <p>This invitation works once, until {localTime(invitation.expiresAt)}. Then approve the device here.</p>
      {invitation.link && (
        <>
          <h3>Phone or browser</h3>
          <p>Scan the code, or open the link. The device must be in your Tailscale network.</p>
          <Picture text={invitation.link} />
          <Command text={invitation.link} />
        </>
      )}
      <h3>Computer with fk</h3>
      <Command text={`fk device join ${invitation.token}`} />
    </>
  );
}

/** A QR code. It stays black on white, because some cameras cannot read the reverse. */
function Picture({ text }: { text: string }) {
  const { data, size } = encode(text, { border: 4 });
  const path = data.flatMap((row, y) => row.map((dark, x) => (dark ? `M${x} ${y}h1v1h-1z` : ""))).join("");
  return (
    <svg className="qr-code" viewBox={`0 0 ${size} ${size}`} role="img" aria-label="QR code of the link" shapeRendering="crispEdges">
      <rect width={size} height={size} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}
