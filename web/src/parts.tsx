import { Button, CodeSnippet, InlineLoading, Modal } from "@carbon/react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useLocation } from "react-router";

import { bonfire } from "./appearance";
import { messageOf } from "./api";
import { DataAge, type Live, Notice } from "./live";

interface ScreenProps {
  title: string;
  live?: Live<unknown>;
  action?: ReactNode;
  /** The picture behind the screen. Without one, the content lies on a board. */
  scene?: "shrine" | "shrine-dark" | "menu";
  children: ReactNode;
}

/** The title, the age and the one main action of a screen. */
export function Screen({ title, live, action, scene, children }: ScreenProps) {
  const heading = useRef<HTMLHeadingElement>(null);
  const { pathname } = useLocation();
  useEffect(() => {
    document.title = `${title} · Firekeeper`;
  }, [title]);
  // A screen reader starts at the title of the new screen.
  useEffect(() => heading.current?.focus(), [pathname]);
  return (
    <div className={bonfire && scene ? `screen scene scene--${scene}` : "screen"}>
      {bonfire && (scene === "shrine" || scene === "shrine-dark") && (
        <div className="shrine" aria-hidden="true">
          <div className="shrine__stone">
            <div className="shrine__fire">
              <div className="shrine__flame" />
              <div className="shrine__smoke" />
              <div className="shrine__sparks" />
            </div>
          </div>
        </div>
      )}
      <header className="screen__header">
        <div>
          <h1 ref={heading} tabIndex={-1}>
            {title}
          </h1>
          {live && <DataAge live={live} />}
        </div>
        {action && <div className="actions">{action}</div>}
      </header>
      {!bonfire || scene ? children : <div className="board">{children}</div>}
    </div>
  );
}

/** A part of a screen, or with `grouped` a part of a group that has its own heading. */
export function Section({ title, grouped, action, children }: { title: string; grouped?: boolean; action?: ReactNode; children: ReactNode }) {
  const Heading = grouped ? "h3" : "h2";
  return (
    <section className="section">
      <div className="section__header">
        <Heading>{title}</Heading>
        {action && <div className="actions">{action}</div>}
      </div>
      {children}
    </section>
  );
}

export interface Column<Row> {
  title: string;
  cell: (row: Row) => ReactNode;
}

/** A table that becomes a list of cards on a phone. The roles keep its meaning there. */
export function Rows<Row>({ label, columns, rows, id, empty }: { label: string; columns: Column<Row>[]; rows: Row[]; id: (row: Row) => string; empty: ReactNode }) {
  if (rows.length === 0) return <p className="empty">{empty}</p>;
  return (
    <table className="rows" role="table" aria-label={label}>
      <thead role="rowgroup">
        <tr role="row">
          {columns.map((column) => (
            <th key={column.title} role="columnheader" scope="col">
              {column.title}
            </th>
          ))}
        </tr>
      </thead>
      <tbody role="rowgroup">
        {rows.map((row) => (
          <tr key={id(row)} role="row">
            {columns.map((column) => (
              <td key={column.title} role="cell" data-title={column.title}>
                {column.cell(row)}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** Leaves out a fact without a value. */
export function Facts({ facts, narrow }: { facts: [string, ReactNode][]; narrow?: boolean }) {
  return (
    <dl className={narrow ? "facts facts--narrow" : "facts"}>
      {facts.map(
        ([name, value]) =>
          value && (
            <div key={name}>
              <dt>{name}</dt>
              <dd>{value}</dd>
            </div>
          ),
      )}
    </dl>
  );
}

/** The address of a route opens in a new tab, so this page stays. */
export function RouteLink({ url }: { url: string }) {
  return (
    <a href={url} target="_blank" rel="noreferrer">
      {url.replace(/^https?:\/\//, "")}
    </a>
  );
}

/** A command that only a terminal can run. */
export function Command({ text }: { text: string }) {
  return (
    <CodeSnippet type="single" feedback="Copied" aria-label={`Copy ${text}`}>
      {text}
    </CodeSnippet>
  );
}

/** Runs changes one at a time and shows the last error. */
export function useAction(done: () => void) {
  const [running, setRunning] = useState("");
  const [error, setError] = useState("");
  const run = async (name: string, action: () => Promise<unknown>): Promise<boolean> => {
    setRunning(name);
    setError("");
    try {
      await action();
      done();
      return true;
    } catch (failure) {
      setError(messageOf(failure));
      return false;
    } finally {
      setRunning("");
    }
  };
  const status = running ? <InlineLoading description={`${running}…`} /> : error ? <Notice kind="error" title="Nothing changed" text={error} /> : null;
  return { run, running: running !== "", error, status };
}

interface ConfirmProps {
  label: string;
  title: string;
  children: ReactNode;
  confirm: string;
  danger?: boolean;
  disabled?: boolean;
  /** False while the dialog cannot act yet. */
  ready?: boolean;
  kind?: "ghost" | "tertiary" | "danger--ghost" | "primary";
  startOpen?: boolean;
  action: () => Promise<unknown>;
  done: () => void;
}

/** A button that asks before it acts. It stays open when the action fails. */
export function Confirm({ label, title, children, confirm, danger, disabled, ready = true, kind = "ghost", startOpen = false, action, done }: ConfirmProps) {
  const [open, setOpen] = useState(startOpen);
  const button = useRef<HTMLButtonElement>(null);
  const { run, running, status } = useAction(done);
  const close = () => {
    setOpen(false);
    button.current?.focus();
  };
  return (
    <>
      <Button ref={button} kind={kind} size="md" disabled={disabled} onClick={() => setOpen(true)}>
        {label}
      </Button>
      {open && (
        <Modal
          open
          danger={danger}
          modalHeading={title}
          primaryButtonText={confirm}
          secondaryButtonText="Cancel"
          primaryButtonDisabled={running || !ready}
          onRequestClose={close}
          onRequestSubmit={async () => (await run(confirm, action)) && close()}
        >
          <div className="stack">
            {children}
            {status}
          </div>
        </Modal>
      )}
    </>
  );
}
