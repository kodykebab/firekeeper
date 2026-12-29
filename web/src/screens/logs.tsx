import { Button } from "@carbon/react";
import { useEffect, useRef, useState } from "react";

import { isForbidden, messageOf, workloads } from "../api";
import { Notice } from "../live";

const maximumCharacters = 200_000;
const tail = 200;

/** Follows the output until the user stops it or leaves the screen. It starts by itself when the logs explain a problem. */
export function Logs({ workloadId, open }: { workloadId: string; open: boolean }) {
  const [following, setFollowing] = useState(open);
  const [forbidden, setForbidden] = useState(false);
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  const output = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (!following) return;
    const abort = new AbortController();
    const decoder = new TextDecoder();
    setText("");
    setError("");
    (async () => {
      try {
        for await (const part of workloads.streamLogs({ workloadId, follow: true, tail }, { signal: abort.signal })) {
          setText((last) => (last + decoder.decode(part.data, { stream: true })).slice(-maximumCharacters));
        }
      } catch (failure) {
        if (isForbidden(failure)) setForbidden(true);
        else if (!abort.signal.aborted) setError(messageOf(failure));
      }
      if (!abort.signal.aborted) setFollowing(false);
    })();
    return () => abort.abort();
  }, [following, workloadId]);

  useEffect(() => {
    if (output.current) output.current.scrollTop = output.current.scrollHeight;
  }, [text]);

  if (forbidden) return <p className="empty">The role of this device does not include the logs.</p>;
  return (
    <>
      <div className="actions actions--start">
        <Button size="md" kind="tertiary" onClick={() => setFollowing(!following)}>
          {following ? "Stop following" : "Follow logs"}
        </Button>
      </div>
      {error && <Notice kind="error" title="The logs ended" text={error} />}
      {(following || text) && (
        <pre ref={output} className="output output--logs" tabIndex={0} aria-label="Logs">
          {text || "No output yet."}
        </pre>
      )}
    </>
  );
}
