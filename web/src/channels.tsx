import { Checkbox, CheckboxGroup, PasswordInput, Select, SelectItem, TextInput } from "@carbon/react";
import { useId, useRef, useState, type RefObject } from "react";

import { change, channels, deadline } from "./api";
import { type Channel, type ChannelFilter, ChannelKind } from "./gen/firekeeper/v1/channel_pb";
import { Confirm, Rows, Section } from "./parts";
import { State } from "./status";
import { localTime, word } from "./words";

/** The places that get a message when something fails. */
export function Channels({ channels: list, refresh, supportsFilters }: { channels: Channel[]; supportsFilters: boolean; refresh: () => void }) {
  return (
    <Section title="Messages" grouped action={<AddChannel refresh={refresh} supportsFilters={supportsFilters} />}>
      <Rows
        label="Channels for messages"
        rows={list}
        id={(channel) => channel.name}
        empty="Nobody hears about a failure. Add a channel to get a message on your phone."
        columns={[
          { title: "Name", cell: (channel) => channel.name },
          { title: "Goes to", cell: (channel) => `${word(ChannelKind, channel.kind)} at ${channel.host}` },
          { title: "Filter", cell: ({ filter }) => [
            filter?.errorsOnly && "Errors only",
            filter?.categories.join(", "),
            filter?.stacks.length && `Stacks: ${filter.stacks.join(", ")}`,
          ].filter(Boolean).join(" · ") || "All" },
          { title: "State", cell: (channel) => (channel.problem ? <State tone="bad" text={channel.problem} /> : <State tone="good" text="Works" />) },
          { title: "Last message", cell: (channel) => localTime(channel.sentAt) },
          {
            title: "Actions",
            cell: (channel) => (
              <div className="actions actions--start">
                {supportsFilters && <EditFilter channel={channel} refresh={refresh} />}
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

const categories = ["nodes", "workloads", "deployments", "backups", "tasks", "storage","updates"];

function readFilter(form: HTMLFormElement) {
  const data = new FormData(form);
  return {
    errorsOnly: data.has("errors"),
    categories: data.getAll("category").map(String),
    stacks: String(data.get("stacks") ?? "").trim().split(/[,\s]+/).filter(Boolean),
  };
}

function FilterFields({ form, filter }: { form: RefObject<HTMLFormElement | null>; filter?: ChannelFilter }) {
  const id = useId();
  return (
    <form ref={form} className="stack" onSubmit={(event) => event.preventDefault()}>
      <Checkbox id={id + "-errors"} name="errors" labelText="Errors only" defaultChecked={filter?.errorsOnly}
        helperText="Skip disk forecasts and overdue backup warnings." />
      <CheckboxGroup legendText="Categories (leave empty for all)">
        {categories.map((category) => (
          <Checkbox key={category} id={id + category} name="category" value={category}
            defaultChecked={filter?.categories.includes(category)}
            labelText={category[0].toUpperCase() + category.slice(1)} />
        ))}
      </CheckboxGroup>
      <TextInput id={id + "-stacks"} name="stacks" labelText="Stacks (optional)" placeholder="shop, notes"
        defaultValue={filter?.stacks.join(", ")} helperText="Separate names with commas. With a stack list, select Nodes or Storage explicitly to include cluster alerts." />
    </form>
  );
}

function EditFilter({ channel, refresh }: { channel: Channel; refresh: () => void }) {
  const form = useRef<HTMLFormElement>(null);
  return (
    <Confirm label="Filter" title={`Messages for ${channel.name}`} confirm="Save filter" done={refresh}
      action={() => change((id) => channels.filterChannel({ change: id, name: channel.name, filter: readFilter(form.current!) }, deadline()))}>
      <p>Changes apply to new problems. Queued messages and recoveries keep their original recipients.</p>
      <FilterFields form={form} filter={channel.filter} />
    </Confirm>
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

function AddChannel({ refresh, supportsFilters }: { supportsFilters: boolean; refresh: () => void }) {
  const form = useRef<HTMLFormElement>(null);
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
      action={() => {
        const selected = form.current ? readFilter(form.current) : undefined;
        const filter = selected && (selected.errorsOnly || selected.categories.length || selected.stacks.length) ? selected : undefined;
        return change((id) => channels.setChannel({ change: id, name: values.name, kind: chosen.kind, ...filled(), filter }, deadline()));
      }}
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
      {supportsFilters ? <><FilterFields form={form} /><p>Leave the filter empty to keep an existing channel’s settings.</p></> : <p>Upgrade the controller to filter messages. This channel receives everything.</p>}
      <p>Firekeeper sends a first message now, and saves the channel only when it arrives.</p>
    </Confirm>
  );
}
