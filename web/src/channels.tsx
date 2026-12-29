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
    <Section title="Messages" grouped action={<AddChannel refresh={refresh} />}>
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

const start = { name: "", url: "", token: "", recipient: "", sender: "", user: "" };

type FieldName = Exclude<keyof typeof start, "name">;
interface Field {
  name: FieldName;
  label: string;
  placeholder?: string;
  help?: string;
}

const token: Field = { name: "token", label: "Access token (optional)" };

/** What each kind of channel needs. The order is the order in the dialog. */
const kinds: { kind: ChannelKind; text: string; fields: Field[] }[] = [
  {
    kind: ChannelKind.NTFY,
    text: "ntfy",
    fields: [{ name: "url", label: "URL", placeholder: "https://ntfy.sh/fk-8c1fh2m0qz", help: "Everybody who knows the topic can read the messages. Use a long random name." }, token],
  },
  {
    kind: ChannelKind.GOTIFY,
    text: "Gotify",
    fields: [
      { name: "url", label: "URL of the server", placeholder: "https://gotify.example.com" },
      { name: "token", label: "Token of the app" },
    ],
  },
  {
    kind: ChannelKind.DISCORD,
    text: "Discord",
    fields: [{ name: "url", label: "URL of the webhook", placeholder: "https://discord.com/api/webhooks/…", help: "In Discord: Edit channel, Integrations, Webhooks." }],
  },
  {
    kind: ChannelKind.TELEGRAM,
    text: "Telegram",
    fields: [
      { name: "token", label: "Token of the bot" },
      { name: "recipient", label: "ID of the chat", placeholder: "123456789", help: "Send a message to the bot first. A bot cannot start a chat." },
    ],
  },
  {
    kind: ChannelKind.EMAIL,
    text: "Email",
    fields: [
      { name: "url", label: "Mail server", placeholder: "smtps://smtp.example.com" },
      { name: "sender", label: "From", placeholder: "home@example.com" },
      { name: "recipient", label: "To", placeholder: "me@example.com" },
      { name: "token", label: "Password (optional)" },
      { name: "user", label: "User (optional)", help: "Only if the login is not the address of the sender." },
    ],
  },
  {
    kind: ChannelKind.WEBHOOK,
    text: "Webhook with JSON",
    fields: [{ name: "url", label: "URL", placeholder: "https://example.com/hook", help: "The UI cannot show the whole URL later." }, token],
  },
];

function AddChannel({ refresh }: { refresh: () => void }) {
  const [chosen, setChosen] = useState(kinds[0]);
  const [values, setValues] = useState(start);
  const input = (name: keyof typeof start) => ({
    id: `channel-${name}`,
    value: values[name],
    autoComplete: "off",
    onChange: (event: { target: { value: string } }) => setValues({ ...values, [name]: event.target.value }),
  });
  // A value of another kind that the dialog does not show must not go out.
  const filled = () => Object.fromEntries(chosen.fields.map(({ name }) => [name, values[name].trim()]));
  return (
    <Confirm
      label="Add channel"
      title="Add a channel"
      confirm="Send and save"
      kind="tertiary"
      action={() => change((id) => channels.setChannel({ change: id, name: values.name, kind: chosen.kind, ...filled() }, deadline()))}
      done={() => {
        setValues(start);
        refresh();
      }}
    >
      <TextInput {...input("name")} labelText="Name" placeholder="phone" />
      <Select id="channel-kind" labelText="Kind" value={chosen.kind} onChange={(event) => setChosen(kinds.find(({ kind }) => String(kind) === event.target.value) ?? kinds[0])}>
        {kinds.map(({ kind, text }) => (
          <SelectItem key={kind} value={kind} text={text} />
        ))}
      </Select>
      {chosen.fields.map(({ name, label, placeholder, help }) =>
        name === "token" ? (
          <PasswordInput key={name} {...input(name)} labelText={label} />
        ) : (
          <TextInput key={name} {...input(name)} labelText={label} placeholder={placeholder} helperText={help} />
        ),
      )}
      <p>Firekeeper sends a first message now, and saves the channel only when it arrives.</p>
    </Confirm>
  );
}
