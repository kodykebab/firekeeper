import { startAuthentication, startRegistration } from "@simplewebauthn/browser";

/** `fk ui` serves on this computer without encryption. The address in the tailnet has HTTPS, and a passkey signs in there. */
export const onTailnet = location.protocol === "https:";

export interface SignedIn {
  approved: boolean;
  fingerprint: string;
}

async function post(step: string, body: object = {}) {
  const response = await fetch(`/passkey/${step}`, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!response.ok) throw new Error((await response.text()).trim());
  return response.json();
}

export async function signIn(): Promise<SignedIn> {
  const { ceremony, options } = await post("sign-in-options");
  const credential = await startAuthentication({ optionsJSON: options }).catch(explain);
  return post("sign-in", { ceremony, credential });
}

/** Makes a passkey for this browser with the secret of an invitation. */
export async function join(secret: string, name: string): Promise<SignedIn> {
  const { ceremony, options } = await post("new-options", { secret, name });
  const credential = await startRegistration({ optionsJSON: options }).catch(explain);
  return post("new", { ceremony, credential });
}

export async function signOut(): Promise<void> {
  await post("sign-out");
  location.assign("/");
}

function explain(error: unknown): never {
  if (error instanceof Error && error.name === "NotAllowedError") throw new Error("The passkey was not used. Try again.");
  throw error;
}
