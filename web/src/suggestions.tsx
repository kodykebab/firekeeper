import { change, deadline, metrics } from "./api";
import { MemorySuggestions } from "./gen/firekeeper/v1/node_pb";
import { Confirm, Section } from "./parts";

/** The choice between careful and saving suggestions for memory. */
export function Suggestions({ memory, refresh }: { memory: MemorySuggestions; refresh: () => void }) {
  const set = (suggestions: MemorySuggestions) => () => change((id) => metrics.setMemorySuggestions({ change: id, suggestions }, deadline()));
  const saving = memory === MemorySuggestions.SAVING;
  const action = saving ? (
    <Confirm label="Suggest carefully" title="Suggest carefully?" confirm="Suggest carefully" kind="tertiary" action={set(MemorySuggestions.CAREFUL)} done={refresh}>
      <p>Suggestions for less memory then count the highest use of a container. No limit changes by itself.</p>
    </Confirm>
  ) : (
    <Confirm label="Save more memory" title="Save more memory?" confirm="Save more memory" kind="tertiary" action={set(MemorySuggestions.SAVING)} done={refresh}>
      <p>Suggestions for less memory then count the average use. If you follow one, the system can end an app when it needs more for a moment. No limit changes by itself.</p>
    </Confirm>
  );
  return (
    <Section title="Memory suggestions" grouped action={action}>
      <p>{saving ? "Saving. Suggestions count the average use of memory." : "Careful. Suggestions count the highest use of memory."}</p>
    </Section>
  );
}
