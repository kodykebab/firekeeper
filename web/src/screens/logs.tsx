import { Button, Search } from "@carbon/react";
import { useEffect, useRef, useState } from "react";

import { deploys, isForbidden, messageOf, workloads } from "../api";
import { Notice } from "../live";

const maximumCharacters = 200_000;
const tail = 200;

type Read = (signal: AbortSignal) => AsyncIterable<Uint8Array>;

/** Collects the end of an output while `active` is true. Another key starts again. */
function useOutput(key: string, active: boolean, read: Read, ended: () => void) {
  const [output, setOutput] = useState({ text: "", trimmed: false });
  const [error, setError] = useState("");
  const [forbidden, setForbidden] = useState(false);
  useEffect(() => {
    if (!active) return;
    const abort = new AbortController();
    const decoder = new TextDecoder();
    setOutput({ text: "", trimmed: false });
    setError("");
    (async () => {
      try {
        for await (const part of read(abort.signal)) {
          const chunk = decoder.decode(part, { stream: true });
          setOutput((last) => {
            const text = last.text + chunk;
            return { text: text.slice(-maximumCharacters), trimmed: last.trimmed || text.length > maximumCharacters };
          });
        }
      } catch (failure) {
        if (isForbidden(failure)) setForbidden(true);
        else if (!abort.signal.aborted) setError(messageOf(failure));
      }
      if (!abort.signal.aborted) ended();
    })();
    return () => abort.abort();
  }, [active, key]);
  return { ...output, error, forbidden };
}

function Output({ label, text, trimmed, empty }: { label: string; text: string; trimmed: boolean; empty: string }) {
  const output = useRef<HTMLPreElement>(null);
  const [query, setQuery] = useState("");
  const [held, setHeld] = useState<string>();
  const source = held ?? text;
  const needle = query.toLowerCase();
  const lines = needle ? source.split("\n").filter((line) => line.toLowerCase().includes(needle)) : undefined;
  useEffect(() => {
    if (output.current && held === undefined) output.current.scrollTop = output.current.scrollHeight;
  }, [text, held, query]);
  return (
    <>
      <div className="actions">
        <Search
          size="md"
          labelText="Search loaded lines"
          placeholder="Search loaded lines"
          value={query}
          onClear={() => setQuery("")}
          onChange={(event) => setQuery(event.target.value)}
        />
        {lines && <span role="status">{lines.length} matching {lines.length === 1 ? "line" : "lines"}</span>}
        {held !== undefined && <Button size="md" kind="tertiary" onClick={() => setHeld(undefined)}>Jump to latest</Button>}
      </div>
      {trimmed && <p>Earlier output no longer fits in the live buffer.</p>}
      <pre
        ref={output}
        className="output output--logs"
        tabIndex={0}
        aria-label={label}
        onScroll={({ currentTarget: box }) => {
          if (box.scrollHeight - box.scrollTop - box.clientHeight > 2) setHeld(source);
        }}
      >
        {lines ? lines.join("\n") || "No matching lines." : source || empty}
      </pre>
    </>
  );
}

const Forbidden = () => <p className="empty">The role of this device does not include the logs.</p>;

/** Follows the output until the user stops it or leaves the logs. */
export function Logs({ workloadId }: { workloadId: string }) {
  const [following, setFollowing] = useState(true);
  const read: Read = async function* (signal) {
    for await (const part of workloads.streamLogs({ workloadId, follow: true, tail }, { signal })) yield part.data;
  };
  const { text, trimmed, error, forbidden } = useOutput(workloadId, following, read, () => setFollowing(false));
  if (forbidden) return <Forbidden />;
  return (
    <>
      <div className="actions actions--start">
        <Button size="md" kind="tertiary" onClick={() => setFollowing(!following)}>
          {following ? "Stop following" : "Follow logs"}
        </Button>
      </div>
      {error && <Notice kind="error" title="The logs ended" text={error} />}
      {(following || text) && <Output label="Log output" text={text} trimmed={trimmed} empty="No output yet." />}
    </>
  );
}

/** The log of one build. It grows while the build runs. */
export function BuildLog({ deployId, running, ended }: { deployId: string; running: boolean; ended: () => void }) {
  const read: Read = async function* (signal) {
    for await (const part of deploys.streamDeployLog({ deployId }, { signal })) yield part.log;
  };
  const { text, trimmed, error, forbidden } = useOutput(deployId, true, read, ended);
  if (forbidden) return <Forbidden />;
  return (
    <>
      {error && <Notice kind="error" title="The log ended" text={error} />}
      <Output label="Build log" text={text} trimmed={trimmed} empty={running ? "No output yet." : "This build has no saved log."} />
    </>
  );
}
