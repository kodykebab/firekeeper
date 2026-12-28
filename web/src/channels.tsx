import { PasswordInput, Select, SelectItem, TextInput } from "@carbon/react";
import { useState } from "react";

import { change, channels, deadline } from "./api";
import { type Channel, ChannelKind } from "./gen/firekeeper/v1/channel_pb";
import { Confirm, Rows, Section } from "./parts";
import { State } from "./status";
import { localTime, word } from "./words";

/** The places that get a message when something fails. */
export function Channels({ channels: list, refresh }: { channels: Channel[]; refresh: () => void }) {
  return (
    <Section title="Messages" action={<AddChannel refresh={refresh} />}>
      <Rows
        label="Channels for messages"
        rows={list}
        id={(channel) => channel.name}
        empty="Nobody hears about a failure. Add a channel to get a message on your phone."
        columns={[
          { title: "Name", cell: (channel) => channel.name },
          { title: "Goes to", cell: (channel) => `${word(ChannelKind, channel.kind)} at ${channel.host}` },
          { title: "State", cell: (channel) => (channel.problem ? <State tone="bad" text={channel.problem} /> : <State tone="good" text="Works" />) },
          { title: "Last message", cell: (channel) => localTime(channel.sentAt) },
          {
            title: "Actions",
            cell: (channel) => (
              <div className="actions actions--start">
                <Confirm
                  label="Remove"
                  title={`Remove ${channel.name}?`}
                  confirm="Remove"
                  danger
                  kind="danger--ghost"
                  action={() => change((id) => channels.removeChannel({ change: id, name: channel.name }, deadline()))}
                  done={refresh}
                >
                  <p>{list.length === 1 ? "Nobody hears about a failure after this." : "The other channels continue."}</p>
                </Confirm>
              </div>
            ),
          },
        ]}
      />
    </Section>
  );
}

const start = { name: "", kind: String(ChannelKind.NTFY), url: "", token: "" };

function AddChannel({ refresh }: { refresh: () => void }) {
  const [values, setValues] = useState(start);
  const field = (name: keyof typeof start) => ({ id: `channel-${name}`, value: values[name], onChange: (event: { target: { value: string } }) => setValues({ ...values, [name]: event.target.value }) });
  const ntfy = values.kind === start.kind;
  return (
    <Confirm
      label="Add channel"
      title="Add a channel"
      confirm="Send and save"
      kind="tertiary"
      action={() => change((id) => channels.setChannel({ change: id, name: values.name, kind: Number(values.kind), url: values.url.trim(), token: values.token.trim() }, deadline()))}
      done={() => {
        setValues(start);
        refresh();
      }}
    >
      <TextInput {...field("name")} labelText="Name" placeholder="phone" />
      <Select {...field("kind")} labelText="Kind">
        <SelectItem value={String(ChannelKind.NTFY)} text="ntfy" />
        <SelectItem value={String(ChannelKind.WEBHOOK)} text="Webhook with JSON" />
      </Select>
      <TextInput
        {...field("url")}
        labelText="URL"
        autoComplete="off"
        placeholder={ntfy ? "https://ntfy.sh/fk-8c1fh2m0qz" : "https://example.com/hook"}
        helperText={ntfy ? "Everybody who knows the topic can read the messages. Use a long random name." : "The UI cannot show the whole URL later."}
      />
      <PasswordInput {...field("token")} labelText="Access token (optional)" autoComplete="off" />
      <p>Firekeeper sends a first message now, and saves the channel only when it arrives.</p>
    </Confirm>
  );
}
