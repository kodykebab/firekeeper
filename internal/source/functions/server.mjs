// Serves each file of the directory as one function: hello.js answers at /hello, and index.js at the address of its directory.
import { createServer } from "node:http";
import { readdirSync } from "node:fs";
import { dirname, join, relative, sep } from "node:path";
import { Readable } from "node:stream";
import { finished, pipeline } from "node:stream/promises";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = dirname(dirname(fileURLToPath(import.meta.url)));

/** The files by address. A name that starts with "_" or "." is code that functions share. */
function find(directory, found = new Map()) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    if (/^[_.]/.test(entry.name) || entry.name === "node_modules") continue;
    const path = join(directory, entry.name);
    if (entry.isDirectory()) find(path, found);
    if (!entry.isFile() || !/\.m?[jt]s$/.test(entry.name) || /\.(d|test|spec|config)\.m?[jt]s$/.test(entry.name)) continue;
    const address = "/" + relative(root, path).split(sep).join("/").replace(/\.m?[jt]s$/, "").replace(/(^|\/)index$/, "");
    if (found.has(address)) throw new Error(`${found.get(address)} and ${path} have the same address ${address}`);
    found.set(address, path);
  }
  return found;
}

const functions = find(root);
if (process.argv.includes("--list")) {
  for (const path of functions.values()) console.log(path);
  process.exit(functions.size > 0 ? 0 : (console.error("The directory has no function. Add a file such as hello.js."), 1));
}

async function call(request, path) {
  const handler = (await import(pathToFileURL(path))).default;
  if (typeof handler !== "function") throw new Error(`${relative(root, path)} has no function as its default export`);
  const result = await handler(request);
  if (result instanceof Response) return result;
  if (result === undefined || result === null) return new Response(null, { status: 204 });
  return typeof result === "string" ? new Response(result) : Response.json(result);
}

async function answer(incoming) {
  const url = new URL(`http://${incoming.headers.host ?? "localhost"}${incoming.url}`);
  const path = functions.get(url.pathname === "/" ? "/" : url.pathname.replace(/\/$/, ""));
  if (!path) return new Response("There is no such function.\n", { status: 404 });
  const headers = new Headers();
  for (let index = 0; index < incoming.rawHeaders.length; index += 2) headers.append(incoming.rawHeaders[index], incoming.rawHeaders[index + 1]);
  const body = ["GET", "HEAD"].includes(incoming.method) ? undefined : Readable.toWeb(incoming);
  return call(new Request(url, { method: incoming.method, headers, body, duplex: "half" }), path);
}

/** Reads what the function left of the request. A close with unread data can destroy the answer on its way. */
async function readRest(incoming) {
  if (incoming.readableEnded) return;
  incoming.removeAllListeners("data").resume();
  await finished(incoming).catch(() => {}); // the caller left
}

const server = createServer(async (incoming, outgoing) => {
  try {
    const response = await answer(incoming);
    outgoing.statusCode = response.status;
    for (const [name, value] of response.headers) if (name !== "set-cookie") outgoing.setHeader(name, value);
    if (response.headers.getSetCookie().length > 0) outgoing.setHeader("set-cookie", response.headers.getSetCookie());
    if (response.body) await pipeline(Readable.fromWeb(response.body), outgoing, { end: false });
    await readRest(incoming);
    outgoing.end();
  } catch (error) {
    if (error.code === "ERR_STREAM_PREMATURE_CLOSE") return; // the caller left
    console.error("%s %s failed:", incoming.method, incoming.url.split("?")[0], error);
    if (outgoing.headersSent) return outgoing.destroy();
    await readRest(incoming);
    outgoing.writeHead(500, { "content-type": "text/plain" }).end("The function failed.\n");
  }
});
server.listen(Number(process.env.PORT || 8080), () => console.log(`Serving ${functions.size} functions: ${[...functions.keys()].sort().join(" ")}`));

// The first process of a container ignores a signal that it does not handle.
for (const signal of ["SIGTERM", "SIGINT"]) process.on(signal, () => server.close(() => process.exit(0)).closeIdleConnections());
