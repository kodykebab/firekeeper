import { InlineLoading, PasswordInput } from "@carbon/react";
import { useState } from "react";

import { cloudflare, deadline } from "./api";
import type { Cloudflare, PublicName } from "./gen/firekeeper/v1/cloudflare_pb";
import { Notice } from "./live";
import { Command, Confirm, Rows, Section } from "./parts";
import { State } from "./status";

/** The Cloudflare account that gives public apps their names. */
export function CloudflareAccount({ status, refresh }: { status: Cloudflare; refresh: () => void }) {
  const action = status.connected && !status.leaving ? <Disconnect refresh={refresh} /> : <Connect refresh={refresh} />;
  return (
    <Section title="Cloudflare" grouped action={action}>
      <div className="stack">
        {status.problem && <Notice kind="warning" title="The last look at your Cloudflare account failed" text={status.problem} />}
        {describe(status)}
      </div>
    </Section>
  );
}

function describe(status: Cloudflare) {
  if (!status.connected) return <p>Give public apps a name in your own domain, such as notes.example.com. Your router at home needs no open port.</p>;
  if (status.leaving) return <InlineLoading description="Deleting the tunnel and its names…" />;
  return (
    <>
      <p>
        Apps can use names in {status.domains.join(", ")}. {status.online ? "The tunnel is online." : "The tunnel is offline. Run this command on the node with the router:"}
      </p>
      {!status.online && <Command text="sudo firekeeper-agent-setup cloudflare" />}
      <Rows
        label="Public names"
        rows={status.names}
        id={(name: PublicName) => name.host}
        empty="No app has a public name. Add public_host to the route of a workload."
        columns={[
          { title: "Name", cell: (name) => name.host },
          { title: "State", cell: (name) => (name.problem ? <State tone="warning" text={name.problem} /> : <State tone="good" text="In Cloudflare" />) },
        ]}
      />
    </>
  );
}

function Connect({ refresh }: { refresh: () => void }) {
  const [apiKey, setApiKey] = useState("");
  return (
    <Confirm
      label="Connect account"
      title="Connect to Cloudflare?"
      confirm="Connect"
      kind="tertiary"
      action={() => {
        if (!apiKey) throw new Error("Enter an API key.");
        return cloudflare.connect({ apiKey }, deadline());
      }}
      done={() => {
        setApiKey("");
        refresh();
      }}
    >
      <p>Create an API token in your Cloudflare profile with the permissions Cloudflare Tunnel Edit, Zone Read and DNS Edit.</p>
      <PasswordInput id="cloudflare-key" labelText="API key" autoComplete="off" value={apiKey} onChange={(event) => setApiKey(event.target.value)} />
      <p>Firekeeper creates one tunnel, and one DNS record for each public app. It never changes your other records. Cloudflare can read the traffic of these apps.</p>
    </Confirm>
  );
}

function Disconnect({ refresh }: { refresh: () => void }) {
  return (
    <Confirm label="Disconnect account" title="Disconnect from Cloudflare?" confirm="Disconnect" danger kind="danger--ghost" action={() => cloudflare.disconnect({}, deadline())} done={refresh}>
      <p>All names of public apps in your domain stop. Firekeeper deletes the tunnel, its DNS records and the API key. The apps continue at home.</p>
    </Confirm>
  );
}
