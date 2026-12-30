import type { Duration, Timestamp } from "@bufbuild/protobuf/wkt";
import { durationMs, timestampDate } from "@bufbuild/protobuf/wkt";

/** Turns an enum name such as NOT_IN_MANIFEST into "Not in manifest". */
export function word(names: Record<number, string>, value: number): string {
  const name = names[value] ?? "";
  return value === 0 || !name ? "-" : phrase(name);
}

/** Turns a code such as CRASH_LOOP into "Crash loop". */
export function phrase(code: string): string {
  const text = code.toLowerCase().replaceAll("_", " ");
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** The controller and the runtimes send texts without a capital letter and a period. */
export function sentence(text: string): string {
  const start = text.charAt(0).toUpperCase() + text.slice(1);
  return !text || /[.!?]$/.test(text) ? start : `${start}.`;
}

// The controller writes its advice for the terminal. The page of a workload has a button for each of these commands.
const buttons = {
  "run `fk retry`": "choose Retry",
  "run `fk stop --force`": "choose Force stop",
  "run `fk resolve`": "choose Mark as resolved",
};

/** Names the button instead of the command in an advice of the controller. */
export function forButtons(advice: string): string {
  return Object.entries(buttons).reduce((text, [command, button]) => text.replace(command, button), advice);
}

export function short(milliseconds: number): string {
  const seconds = Math.max(0, Math.floor(milliseconds / 1000));
  if (seconds < 60) return `${seconds} s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min`;
  if (seconds < 48 * 3600) return `${Math.floor(seconds / 3600)} h`;
  return `${Math.floor(seconds / 86400)} days`;
}

/** The age of something, counted on from the answer that contained it. */
export function ageAt(age: Duration | undefined, receivedAt: number, now: number): string {
  return age ? `${short(durationMs(age) + now - receivedAt)} ago` : "never";
}

export function localTime(value: Timestamp | undefined): string {
  return value ? timestampDate(value).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" }) : "-";
}

export function bytes(value: bigint | number): string {
  const mebibytes = Number(value) / 2 ** 20;
  if (mebibytes > 0 && mebibytes < 1) return `${Math.ceil(mebibytes * 1024)} KiB`;
  if (mebibytes >= 2 ** 20) return `${(mebibytes / 2 ** 20).toFixed(1)} TiB`;
  return mebibytes >= 1024 ? `${(mebibytes / 1024).toFixed(1)} GiB` : `${Math.round(mebibytes)} MiB`;
}
