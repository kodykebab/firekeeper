import { PasswordInput, Select, SelectItem, TextArea, TextInput } from "@carbon/react";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { useState } from "react";

import { backups, change, deadline } from "./api";
import type { BackupTarget, BackupTargetSchema } from "./gen/firekeeper/v1/backup_pb";
import type { Node } from "./gen/firekeeper/v1/node_pb";
import { Command, Confirm, Rows, Section } from "./parts";

/** The places for backups. */
export function BackupTargets({ targets, nodes, refresh }: { targets: BackupTarget[]; nodes: Node[]; refresh: () => void }) {
  return (
    <Section title="Targets" action={<SetTarget nodes={nodes} refresh={refresh} />}>
      <Rows
        label="Targets"
        rows={targets}
        id={(target) => target.name}
        empty="No target yet. Add a disk on a node, an S3 bucket or an SSH server."
        columns={[
          { title: "Name", cell: (target) => target.name },
          { title: "Place", cell: placeOf },
          { title: "Used by", cell: (target) => target.stacks.join(", ") || "-" },
          {
            title: "Actions",
            cell: (target) => (
              <div className="actions">
                <SetTarget target={target} nodes={nodes} refresh={refresh} />
                <RemoveTarget target={target} refresh={refresh} />
              </div>
            ),
          },
        ]}
      />
    </Section>
  );
}

function placeOf({ place }: BackupTarget): string {
  switch (place.case) {
    case "directory":
      return `${place.value.directory} on ${place.value.node}`;
    case "s3":
      return `S3 ${place.value.endpoint}/${place.value.bucket}/${place.value.prefix}`;
    case "sftp":
      return `SFTP ${place.value.user}@${place.value.host}:${place.value.port} ${place.value.directory}`;
  }
  return "Unknown to this version";
}

type Kind = "directory" | "s3" | "sftp";
type Values = Record<string, string>;

const kinds: { kind: Kind; text: string }[] = [
  { kind: "directory", text: "A directory on a node" },
  { kind: "s3", text: "An S3 bucket" },
  { kind: "sftp", text: "An SSH server" },
];

function startOf(target: BackupTarget | undefined, nodes: Node[]): Values {
  const place = target?.place;
  const values: Values = { name: target?.name ?? "", node: nodes[0]?.name ?? "", port: "22" };
  switch (place?.case) {
    case "directory":
      return { ...values, node: place.value.node, directory: place.value.directory, filesystem: place.value.filesystemUuid };
    case "s3":
      return { ...values, endpoint: place.value.endpoint, bucket: place.value.bucket, prefix: place.value.prefix, region: place.value.region, accessKey: place.value.accessKey };
    case "sftp":
      return { ...values, host: place.value.host, port: String(place.value.port), user: place.value.user, directory: place.value.directory, hostKey: place.value.hostKey };
  }
  return values;
}

function messageFrom(kind: Kind, values: Values): MessageInitShape<typeof BackupTargetSchema> {
  const { name, node, directory, endpoint, bucket, prefix, region, accessKey, secretKey, host, port, user, privateKey, hostKey } = values;
  switch (kind) {
    case "directory":
      return { name, place: { case: "directory", value: { node, directory, filesystemUuid: values.filesystem } } };
    case "s3":
      return { name, place: { case: "s3", value: { endpoint, bucket, prefix, region, accessKey, secretKey } } };
    case "sftp":
      if (!/^\d+$/.test(port)) throw new Error("Enter a number for the port.");
      return { name, place: { case: "sftp", value: { host, port: Number(port), user, directory, hostKey, privateKey } } };
  }
}

function SetTarget({ target, nodes, refresh }: { target?: BackupTarget; nodes: Node[]; refresh: () => void }) {
  const [kind, setKind] = useState<Kind>(target?.place.case ?? "directory");
  const [values, setValues] = useState(startOf(target, nodes));
  const id = `target-${target?.name ?? "new"}-`;
  const field = (name: string) => ({ id: id + name, value: values[name] ?? "", onChange: (event: { target: { value: string } }) => setValues({ ...values, [name]: event.target.value }) });
  const keep = target ? " (empty keeps the saved one)" : "";
  return (
    <Confirm
      label={target ? "Change" : "Add target"}
      title={target ? `Change ${target.name}` : "Add a target"}
      confirm="Save"
      kind={target ? "ghost" : "tertiary"}
      action={() => change((id) => backups.setBackupTarget({ change: id, target: messageFrom(kind, values) }, deadline()))}
      done={() => {
        // A key must not stay in the page.
        setValues(target ? { ...values, secretKey: "", privateKey: "" } : startOf(undefined, nodes));
        refresh();
      }}
    >
      {!target && (
        <>
          <TextInput {...field("name")} labelText="Name" placeholder="nas" />
          <Select id={`${id}kind`} labelText="Kind" value={kind} onChange={(event) => setKind(event.target.value as Kind)}>
            {kinds.map(({ kind, text }) => (
              <SelectItem key={kind} value={kind} text={text} />
            ))}
          </Select>
        </>
      )}
      {kind === "directory" && (
        <>
          <p>On the node, this command creates the directory and prints the UUID:</p>
          <Command text="sudo firekeeper-agent backup-target create DIRECTORY" />
          <Select {...field("node")} labelText="Node">
            {nodes.map(({ name }) => (
              <SelectItem key={name} value={name} text={name} />
            ))}
          </Select>
          <TextInput {...field("directory")} labelText="Directory" placeholder="/mnt/usb/backups" />
          <TextInput {...field("filesystem")} labelText="UUID of the filesystem" />
        </>
      )}
      {kind === "s3" && (
        <>
          <TextInput {...field("endpoint")} labelText="Endpoint" placeholder="s3.example.com" />
          <TextInput {...field("bucket")} labelText="Bucket" />
          <TextInput {...field("prefix")} labelText="Prefix (optional)" placeholder="home/" />
          <TextInput {...field("region")} labelText="Region (optional)" />
          <TextInput {...field("accessKey")} labelText="Access key" autoComplete="off" />
          <PasswordInput {...field("secretKey")} labelText={`Secret key${keep}`} autoComplete="off" />
        </>
      )}
      {kind === "sftp" && (
        <>
          <TextInput {...field("host")} labelText="Host" placeholder="nas.lan" />
          <TextInput {...field("port")} labelText="Port" inputMode="numeric" />
          <TextInput {...field("user")} labelText="User" />
          <TextInput {...field("directory")} labelText="Directory" placeholder="/volume1/backups" />
          <TextInput {...field("hostKey")} labelText="Public key of the server" placeholder="ssh-ed25519 AAAA..." />
          <TextArea {...field("privateKey")} labelText={`Private key${keep}`} rows={4} autoComplete="off" spellCheck={false} />
        </>
      )}
    </Confirm>
  );
}

function RemoveTarget({ target, refresh }: { target: BackupTarget; refresh: () => void }) {
  return (
    <Confirm
      label="Remove"
      title={`Remove ${target.name}?`}
      confirm="Remove"
      danger
      kind="danger--ghost"
      action={() => change((id) => backups.removeBackupTarget({ change: id, name: target.name, repositories: target.repositories }, deadline()))}
      done={refresh}
    >
      <p>
        {target.repositories === 0
          ? "No stack has backups there."
          : `Firekeeper forgets the keys for the backups of ${target.repositories} ${target.repositories === 1 ? "stack" : "stacks"}. Nobody can read them any more.`}
      </p>
    </Confirm>
  );
}
