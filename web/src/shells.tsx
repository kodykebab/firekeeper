import { access, change, deadline } from "./api";
import { Confirm, Section } from "./parts";

/** The switch for terminals in containers. */
export function Shells({ allowed, refresh }: { allowed: boolean; refresh: () => void }) {
  const set = (allowed: boolean) => () => change((id) => access.allowShells({ change: id, allowed }, deadline()));
  const action = allowed ? (
    <Confirm label="Turn shells off" title="Turn shells off?" confirm="Turn off" danger kind="danger--ghost" action={set(false)} done={refresh}>
      <p>Open shells end within about a minute. The apps continue.</p>
    </Confirm>
  ) : (
    <Confirm label="Turn shells on" title="Turn shells on?" confirm="Turn on" kind="tertiary" action={set(true)} done={refresh}>
      <p>Admins can then run programs in every container of their stacks. They can read everything that the app can read, also its secrets. Each shell is an event.</p>
    </Confirm>
  );
  return (
    <Section title="Shells" grouped action={action}>
      <p>{allowed ? "Shells are on. Admins can open a terminal in the containers of their stacks." : "Shells are off. Nobody can open a terminal in a container."}</p>
    </Section>
  );
}
