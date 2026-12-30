import { saveAppearance } from "./api";
import { onTailnet } from "./session";

export const bonfire = import.meta.env.MODE === "bonfire";

export async function switchAppearance() {
  const next = bonfire ? "carbon" : "bonfire";
  if (!onTailnet) return saveAppearance(next);

  const choice = "__Host-firekeeper-appearance=" + next;
  document.cookie = choice + "; Path=/; Secure; SameSite=Lax; Max-Age=31536000";
  if (!document.cookie.split("; ").includes(choice)) throw new Error("Allow cookies to save the appearance in this browser.");
}
