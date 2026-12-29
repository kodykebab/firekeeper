import { Button } from "@carbon/react";
import { useEffect, useRef, useState } from "react";

import { deploys, isForbidden, messageOf, workloads } from "../api";
import { Notice } from "../live";

const maximumCharacters = 200_000;
const tail = 200;

type Read = (signal: AbortSignal) => AsyncIterable<Uint8Array>;

/** Collects the end of an output while `active` is true. Another key starts again. */
function useOutput(key: string, active: boolean, read: Read, ended: () => void) {
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  const [forbidden, setForbidden] = useState(false);
  useEffect(() => {
    if (!active) return;
    const abort = new AbortController();
    const decoder = new TextDecoder();
    setText("");
    setError("");
    (async () => {
      try {
        for await (const part of read(abort.signal)) {
          setText((last) => (last + decoder.decode(part, { stream: true })).slice(-maximumCharacters));
        }
      } catch (failure) {
        if (isForbidden(failure)) setForbidden(true);
        else if (!abort.signal.aborted) setError(messageOf(failure));
      }
      if (!abort.signal.aborted) ended();
    })();
    return () => abort.abort();
  }, [active, key]);
  return { text, error, forbidden };
}

/** Stays at the newest line. */
function Output({ label, text, empty }: { label: string; text: string; empty: string }) {
  const output = useRef<HTMLPreElement>(null);
  useEffect(() => {
    if (output.current) output.current.scrollTop = output.current.scrollHeight;
  }, [text]);
  return (
    <pre ref={output} className="output output--logs" tabIndex={0} aria-label={label}>
      {text || empty}
    </pre>
  );
}

const Forbidden = () => <p className="empty">The role of this device does not include the logs.</p>;

/** Follows the output until the user stops it or leaves the logs. */
export function Logs({ workloadId }: { workloadId: string }) {
  const [following, setFollowing] = useState(true);
  const read: Read = async function* (signal) {
    for await (const part of workloads.streamLogs({ workloadId, follow: true, tail }, { signal })) yield part.data;
  };
  const { text, error, forbidden } = useOutput(workloadId, following, read, () => setFollowing(false));
  if (forbidden) return <Forbidden />;
  return (
    <>
      <div className="actions actions--start">
        <Button size="md" kind="tertiary" onClick={() => setFollowing(!following)}>
          {following ? "Stop following" : "Follow logs"}
        </Button>
      </div>
      {error && <Notice kind="error" title="The logs ended" text={error} />}
      {(following || text) && <Output label="Log output" text={text} empty="No output yet." />}
    </>
  );
}

/** The log of one build. It grows while the build runs. */
export function BuildLog({ deployId, running, ended }: { deployId: string; running: boolean; ended: () => void }) {
  const read: Read = async function* (signal) {
    for await (const part of deploys.streamDeployLog({ deployId }, { signal })) yield part.log;
  };
  const { text, error, forbidden } = useOutput(deployId, true, read, ended);
  if (forbidden) return <Forbidden />;
  return (
    <>
      {error && <Notice kind="error" title="The log ended" text={error} />}
      <Output label="Build log" text={text} empty={running ? "No output yet." : "This build has no saved log."} />
    </>
  );
}
