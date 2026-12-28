import { Button } from "@carbon/react";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal as Xterm } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef, useState } from "react";

import { terminalSocket } from "../api";
import { Notice } from "../live";

const maximumInput = 32_768;

/** A shell in the container. The keys and the output go through `fk ui` straight to the node. */
export default function Terminal({ workloadId, close }: { workloadId: string; close: () => void }) {
  const place = useRef<HTMLDivElement>(null);
  const leave = useRef<HTMLButtonElement>(null);
  const [connected, setConnected] = useState(false);
  const [end, setEnd] = useState<{ exitCode: number; error?: string }>();

  useEffect(() => {
    const style = getComputedStyle(place.current!);
    const terminal = new Xterm({
      fontFamily: style.fontFamily,
      fontSize: 14,
      screenReaderMode: true,
      theme: { background: style.backgroundColor, foreground: style.color, cursor: style.color, cursorAccent: style.backgroundColor, selectionBackground: style.borderColor },
    });
    const fit = new FitAddon();
    terminal.loadAddon(fit);
    terminal.open(place.current!);
    const socket = terminalSocket(workloadId);
    const encoder = new TextEncoder();
    const sendSize = () => {
      if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ rows: terminal.rows, columns: terminal.cols }));
    };
    let ended = false;
    const finish = (result: { exitCode: number; error?: string }) => {
      if (ended) return;
      ended = true;
      terminal.options.disableStdin = true;
      setEnd(result);
    };

    terminal.onData((text) => {
      const input = encoder.encode(text);
      for (let start = 0; start < input.length && socket.readyState === WebSocket.OPEN; start += maximumInput) {
        socket.send(input.subarray(start, start + maximumInput));
      }
    });
    terminal.onResize(sendSize);
    terminal.attachCustomKeyEventHandler((event) => {
      if (event.key !== "F6" || !event.shiftKey) return true;
      leave.current?.focus();
      return false;
    });
    socket.onopen = () => {
      setConnected(true);
      sendSize();
      terminal.focus();
    };
    socket.onmessage = ({ data }) => (typeof data === "string" ? finish(JSON.parse(data)) : terminal.write(new Uint8Array(data)));
    socket.onclose = () => finish({ exitCode: 0, error: "The connection to fk ui broke. Check that it still runs." });
    const resize = new ResizeObserver(() => fit.fit());
    resize.observe(place.current!);
    return () => {
      ended = true;
      resize.disconnect();
      socket.close();
      terminal.dispose();
    };
  }, [workloadId]);

  return (
    <>
      <div className="actions actions--start">
        <Button ref={leave} size="md" kind="tertiary" onClick={close}>
          Close terminal
        </Button>
        <p className="shell__hint">{end ? "" : connected ? "Shift+F6 leaves the terminal." : "Connecting"}</p>
      </div>
      {end?.error && <Notice kind="error" title="The shell ended" text={end.error} />}
      {end && !end.error && <Notice kind="info" title="The shell ended" text={`Its exit code is ${end.exitCode}.`} />}
      <div ref={place} className="shell" role="group" aria-label="Terminal" />
    </>
  );
}
