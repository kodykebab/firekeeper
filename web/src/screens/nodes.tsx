import { Button, Modal, TextInput } from "@carbon/react";
import { useState } from "react";
import { Link } from "react-router";

import { change, clusterAdmin, deadline, nodes } from "../api";
import { bonfire } from "../appearance";
import { Bonfires } from "../bonfires";
import { Loaded, Notice, useLive } from "../live";
import { Command, Rows, Screen, useAction } from "../parts";
import { NodeState } from "../status";
import { bytes, localTime } from "../words";

const load = async () => {
  const [list, admin] = await Promise.all([nodes.list({}, deadline()), clusterAdmin()]);
  return { list: list.nodes, admin };
};

export function NodesScreen() {
  const live = useLive(load);
  return (
    <Screen
      title="Nodes"
      scene="menu"
      live={live}
      action={
        <>
          <Button as={Link} to="/discovered" size="md" kind="ghost">
            Discovered workloads
          </Button>
          {live.data?.admin && <InviteNode />}
        </>
      }
    >
      <Loaded live={live}>
        {({ list, admin }) => bonfire && list.length > 0 ? (
          <Bonfires nodes={list} receivedAt={live.receivedAt} />
        ) : (
          <Rows
            label="Nodes"
            rows={list}
            id={(node) => node.id}
            empty={admin ? "No nodes yet. Invite the first one, then run the command on its host." : "No nodes visible. Ask a cluster admin for access."}
            columns={[
              { title: "Name", cell: (node) => <Link to={`/nodes/${node.name}`}>{node.name}</Link> },
              { title: "State", cell: (node) => <NodeState node={node} receivedAt={live.receivedAt} /> },
              { title: "Memory", cell: (node) => (node.memoryBytes ? bytes(node.memoryBytes) : "-") },
              { title: "System", cell: (node) => node.operatingSystem || "-" },
              { title: "Agent", cell: (node) => node.agentVersion || "-" },
            ]}
          />
        )}
      </Loaded>
    </Screen>
  );
}

export function InviteNode() {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [invitation, setInvitation] = useState<{ token: string; until: string }>();
  const { run, running, status } = useAction(() => {});
  const close = () => {
    setOpen(false);
    setName("");
    setInvitation(undefined);
  };
  const invite = () =>
    run("Create invitation", async () => {
      const reply = await change((id) => nodes.invite({ change: id, name }, deadline()));
      setInvitation({ token: reply.token, until: localTime(reply.expiresAt) });
    });
  return (
    <>
      <Button size="md" onClick={() => setOpen(true)}>
        Invite node
      </Button>
      {open && (
        <Modal
          open
          modalHeading="Invite a node"
          primaryButtonText={invitation ? "Done" : "Create invitation"}
          secondaryButtonText={invitation ? undefined : "Cancel"}
          primaryButtonDisabled={running || !name}
          onRequestClose={close}
          onRequestSubmit={invitation ? close : invite}
        >
          <div className="stack">
            {invitation ? (
              <>
                <p>Run this command on the host. It works once, until {invitation.until}.</p>
                <Command text={`sudo -u firekeeper firekeeper-agent enroll ${invitation.token}`} />
                <Notice kind="info" title="Then approve the node here" text="Compare the fingerprint that the command prints." />
              </>
            ) : (
              <TextInput
                id="node-name"
                labelText="Name of the node"
                helperText="Manifests refer to this name."
                value={name}
                onChange={(event) => setName(event.target.value)}
                data-modal-primary-focus
              />
            )}
            {status}
          </div>
        </Modal>
      )}
    </>
  );
}
