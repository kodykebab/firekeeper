import { InlineNotification, SkeletonText } from "@carbon/react";
import { type ReactNode, useCallback, useEffect, useRef, useState } from "react";

import { isSignedOut, messageOf } from "./api";
import { onTailnet } from "./session";
import { short } from "./words";

const pollIntervalMs = 4_000;
/** After this time without an answer, the screen says that its data is old. */
const oldAfterMs = 12_000;

export interface Live<Data> {
  data?: Data;
  /** When the last good answer arrived. */
  receivedAt: number;
  error?: unknown;
  refresh: () => void;
}

/** Loads again and again while the page is visible. An error keeps the last data. */
export function useLive<Data>(load: () => Promise<Data>, key = ""): Live<Data> {
  const [state, setState] = useState<{ key: string; data?: Data; receivedAt: number; error?: unknown }>({ key, receivedAt: 0 });
  const [round, setRound] = useState(0);
  const latest = useRef(load);
  latest.current = load;

  useEffect(() => {
    let ended = false;
    let timer: ReturnType<typeof setTimeout>;
    const run = async () => {
      if (document.visibilityState === "visible") {
        try {
          const data = await latest.current();
          if (!ended) setState({ key, data, receivedAt: Date.now() });
        } catch (error) {
          if (!ended) setState((last) => (last.key === key ? { ...last, error } : { key, receivedAt: 0, error }));
        }
      }
      if (!ended) timer = setTimeout(run, pollIntervalMs);
    };
    const wake = () => {
      if (document.visibilityState !== "visible") return;
      clearTimeout(timer);
      run();
    };
    run();
    document.addEventListener("visibilitychange", wake);
    return () => {
      ended = true;
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", wake);
    };
  }, [key, round]);

  const refresh = useCallback(() => setRound((last) => last + 1), []);
  return state.key === key ? { ...state, refresh } : { receivedAt: 0, refresh };
}

/** Returns the time, and renders again every second. */
export function useNow(): number {
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, []);
  return now;
}

/** Shows how old the data of the screen is. */
export function DataAge({ live }: { live: Live<unknown> }) {
  const now = useNow();
  if (!live.receivedAt) return null;
  const age = now - live.receivedAt;
  const old = age > oldAfterMs;
  return <p className={old ? "data-age data-age--old" : "data-age"}>{old ? `Old data, from ${short(age)} ago` : `Updated ${short(age)} ago`}</p>;
}

/** Shows the data, or why there is none. */
export function Loaded<Data>({ live, children }: { live: Live<Data>; children: (data: Data) => ReactNode }) {
  return (
    <>
      {live.error !== undefined && <LoadError error={live.error} hasData={live.data !== undefined} />}
      {live.data !== undefined ? children(live.data) : live.error === undefined && <SkeletonText paragraph lineCount={4} />}
    </>
  );
}

function LoadError({ error, hasData }: { error: unknown; hasData: boolean }) {
  if (isSignedOut(error)) {
    return <Notice kind="error" title="This session ended" text={onTailnet ? "Load this page again to sign in." : "Run `fk ui` again and open the new link."} />;
  }
  return <Notice kind="error" title={hasData ? "The screen shows old data" : "Nothing to show"} text={messageOf(error)} />;
}

/** Shows the commands in a text of the controller, which marks them with backticks. */
export function Text({ text }: { text: string }) {
  return text.split("`").map((part, index) => (index % 2 === 1 ? <code key={index}>{part}</code> : part));
}

export function Notice({ kind, title, text }: { kind: "error" | "warning" | "info" | "success"; title: string; text?: string }) {
  return (
    <InlineNotification kind={kind} title={title} hideCloseButton lowContrast role={kind === "error" ? "alert" : "status"}>
      {text && (
        <p>
          <Text text={text} />
        </p>
      )}
    </InlineNotification>
  );
}
