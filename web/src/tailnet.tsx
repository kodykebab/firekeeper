import { InlineLoading } from "@carbon/react";
import type { ReactNode } from "react";

import { deadline, tailnet } from "./api";
import { type Tailnet, TailnetState } from "./gen/firekeeper/v1/tailnet_pb";
import { Notice } from "./live";
import { Command, Confirm, Section } from "./parts";
import { onTailnet } from "./session";

/** The connection that opens this UI on other devices. */
export function RemoteAccess({ status, refresh }: { status: Tailnet; refresh: () => void }) {
  const off = status.state === TailnetState.OFF;
  // The page would cut off its own connection.
  const action = off ? <Connect refresh={refresh} /> : !onTailnet && <Disconnect refresh={refresh} />;
  return (
    <Section title="Remote access" grouped action={action}>
      <div className="stack">{describe(status)}</div>
    </Section>
  );
}

function describe({ state, loginUrl, host, problem }: Tailnet): ReactNode {
  switch (state) {
    case TailnetState.OFF:
      return (
        <>
          <p>Use this UI on your phone, at home and elsewhere, through your own Tailscale network. The address is not public.</p>
          <Command text="fk tailnet connect" />
        </>
      );
    case TailnetState.NEEDS_LOGIN:
      return (
        <p>
          <Outside to={loginUrl}>Sign in to Tailscale</Outside> to add the controller to your network. Then come back.
        </p>
      );
    case TailnetState.NEEDS_APPROVAL:
      return (
        <p>
          An admin of your Tailscale network must approve the machine in the <Outside to="https://login.tailscale.com/admin/machines">list of machines</Outside>.
        </p>
      );
    case TailnetState.NEEDS_HTTPS:
      return (
        <p>
          Turn on MagicDNS and HTTPS certificates in the <Outside to="https://login.tailscale.com/admin/dns">DNS settings of Tailscale</Outside>.
        </p>
      );
    case TailnetState.NEEDS_CERTIFICATE:
      if (!problem) return <InlineLoading description={`Waiting for the certificate of ${host}…`} />;
      return <Notice kind="warning" title="The certificate failed. The controller tries again within 15 minutes." text={problem} />;
    case TailnetState.ONLINE:
      return (
        <p>
          The address is <Outside to={`https://${host}`}>{host}</Outside>. To add a phone or a browser, invite it under Devices.
        </p>
      );
    default:
      return <InlineLoading description="Connecting to Tailscale…" />;
  }
}

function Outside({ to, children }: { to: string; children: ReactNode }) {
  return (
    <a href={to} target="_blank" rel="noreferrer">
      {children}
    </a>
  );
}

function Connect({ refresh }: { refresh: () => void }) {
  return (
    <Confirm label="Connect" title="Connect to Tailscale?" confirm="Connect" kind="tertiary" action={() => tailnet.connect({}, deadline())} done={refresh}>
      <p>The controller joins your Tailscale network as the machine firekeeper. You sign in on the next page.</p>
      <p>The name of the machine and of your network appears in a public list of certificates. The UI itself stays private.</p>
    </Confirm>
  );
}

function Disconnect({ refresh }: { refresh: () => void }) {
  return (
    <Confirm label="Disconnect" title="Disconnect from Tailscale?" confirm="Disconnect" danger kind="danger--ghost" action={() => tailnet.disconnect({}, deadline())} done={refresh}>
      <p>Phones and other browsers lose this UI. Nodes and computers outside your home network lose the controller. The workloads continue.</p>
      <p>The passkeys work again when the controller returns with the same address.</p>
    </Confirm>
  );
}
