import { Button, InlineLoading, TextInput } from "@carbon/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { type ReactNode, useEffect, useState } from "react";
import { useLocation, useNavigate } from "react-router";

import { deadline, identities, isSignedOut } from "./api";
import { useAction } from "./parts";
import { join, onTailnet, signIn, type SignedIn } from "./session";

const checkIntervalMs = 4_000;

type Access = "unknown" | "signed-out" | "waiting" | "open";

/** Shows the UI only to a browser with a session. `fk ui` has its own session, so it needs no gate. */
export function Gate({ children }: { children: ReactNode }) {
  const { pathname, hash } = useLocation();
  const navigate = useNavigate();
  const [access, setAccess] = useState<Access>(onTailnet ? "unknown" : "open");
  const [fingerprint, setFingerprint] = useState("");

  useEffect(() => {
    if (access !== "unknown" && access !== "waiting") return;
    let ended = false;
    const check = async () => {
      const next = await identities.whoAmI({}, deadline()).then(() => "open" as const, accessAfter);
      if (!ended) setAccess(next);
    };
    if (access === "unknown") check();
    const timer = setInterval(check, checkIntervalMs);
    return () => {
      ended = true;
      clearInterval(timer);
    };
  }, [access]);

  const enter = (session: SignedIn) => {
    setFingerprint(session.fingerprint);
    setAccess(session.approved ? "open" : "waiting");
    if (pathname === "/join") navigate("/", { replace: true });
  };
  if (onTailnet && pathname === "/join") return <Join secret={hash.slice(1)} enter={enter} />;
  switch (access) {
    case "unknown":
      return null;
    case "signed-out":
      return <SignIn enter={enter} />;
    case "waiting":
      return <Waiting fingerprint={fingerprint} />;
    default:
      return children;
  }
}

function accessAfter(error: unknown): Access {
  if (isSignedOut(error)) return "signed-out";
  // Every other error belongs to the screens, which can say more about it.
  return ConnectError.from(error).code === Code.PermissionDenied ? "waiting" : "open";
}

function Door({ title, children }: { title: string; children: ReactNode }) {
  useEffect(() => {
    document.title = `${title} · Firekeeper`;
  }, [title]);
  return (
    <main className="door">
      <p className="door__name">Firekeeper</p>
      <h1>{title}</h1>
      {children}
    </main>
  );
}

function SignIn({ enter }: { enter: (session: SignedIn) => void }) {
  const { run, running, status } = useAction(() => {});
  return (
    <Door title="Sign in">
      <p>Use the passkey of this browser or of your phone.</p>
      <Button disabled={running} onClick={() => run("Sign in", async () => enter(await signIn()))}>
        Sign in with a passkey
      </Button>
      {status}
      <p className="door__hint">No passkey yet? Run this on a computer that has access, then open its link here:</p>
      <code>fk device invite</code>
    </Door>
  );
}

function Join({ secret, enter }: { secret: string; enter: (session: SignedIn) => void }) {
  const [name, setName] = useState(ownName);
  const { run, running, status } = useAction(() => {});
  return (
    <Door title="Add this device">
      <p>A passkey replaces the password. Your device keeps it and asks for your face, finger or PIN.</p>
      <TextInput id="device-name" labelText="Name of this device" value={name} maxLength={40} onChange={(event) => setName(event.target.value)} />
      <Button disabled={running || !name.trim()} onClick={() => run("Create passkey", async () => enter(await join(secret, name.trim())))}>
        Create passkey
      </Button>
      {status}
    </Door>
  );
}

function Waiting({ fingerprint }: { fingerprint: string }) {
  return (
    <Door title="Waiting for approval">
      <p>
        An admin must approve this device, under Settings or with <code>fk device approve</code>.
      </p>
      {fingerprint && (
        <>
          <p>There, compare this fingerprint:</p>
          <code className="fingerprint">{fingerprint}</code>
        </>
      )}
      <InlineLoading description="This page opens by itself after the approval" />
    </Door>
  );
}

function ownName(): string {
  const known = ["iPhone", "iPad", "Android", "Macintosh", "Windows", "Linux"].find((name) => navigator.userAgent.includes(name));
  return { Macintosh: "Mac", Android: "Android phone" }[known ?? ""] ?? known ?? "";
}
