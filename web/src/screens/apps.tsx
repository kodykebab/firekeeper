import { Button, Checkbox, CheckboxGroup, Modal, Select, SelectItem, TextInput } from "@carbon/react";
import { Application, Book, DataBase, ChartLine, Development, Music, Tools, WorkflowAutomation, Task } from "@carbon/icons-react";
import { useRef, useState } from "react";
import { Link } from "react-router";

import { Catalogs } from "../catalogs";
import { type App, type AppUpdate, type CatalogServiceDraftResponse, UpdateState } from "../gen/firekeeper/v1/catalog_pb";
import { messageOf, backups, catalog, change, deadline, ifAllowed, nodes, secrets, stacks } from "../api";
import { Loaded, Notice, useLive } from "../live";
import { Confirm, Facts, Rows, Screen, Section, useAction } from "../parts";
import { State, type Tone } from "../status";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { bytes, localTime, word } from "../words";

const load = async () => {
  const [list, updateList, nodeList, targetList, catalogList] = await Promise.all([
    catalog.list({}, deadline()),
    catalog.listUpdates({}, deadline()),
    nodes.list({}, deadline()),
    ifAllowed(backups.listBackupTargets({}, deadline())),
    ifAllowed(catalog.listCatalogs({}, deadline())),
  ]);
  return {
    apps: list.apps,
    updates: updateList.updates,
    catalogs: catalogList?.catalogs,
    places: { nodes: nodeList.nodes.map(({ name }) => name), targets: (targetList?.targets ?? []).map(({ name }) => name) },
  };
};

interface Places {
  nodes: string[];
  targets: string[];
}

export function AppsScreen() {
  const live = useLive(load);
  return (
    <Screen title="Apps" live={live}>
      <p>Firekeeper installs these apps with their storage and passwords. An app that needs your local network asks you first.</p>
      <Loaded live={live}>
        {({ apps, updates, catalogs, places }) => (
          <>
            {updates.length > 0 && <Updates updates={updates} refresh={live.refresh} />}
            <Collection apps={apps} places={places} showCatalog={Boolean(catalogs?.length)} />
            {catalogs && <Catalogs catalogs={catalogs} refresh={live.refresh} />}
          </>
        )}
      </Loaded>
    </Screen>
  );
}

const icons: Record<string, typeof Application> = {
  Media: Music,
  Reading: Book,
  Monitoring: ChartLine,
  Automation: WorkflowAutomation,
  Development,
  Utilities: Tools,
  Productivity: Task,
  Databases: DataBase,
};
function Collection({ apps, places, showCatalog }: { apps: App[]; places: Places; showCatalog: boolean }) {
  const [search, setSearch] = useState("");
  const [category, setCategory] = useState("");
  const [memory, setMemory] = useState("");
  const [storage, setStorage] = useState("");
  const groups = [...new Set(apps.map((a) => a.category).filter(Boolean))].sort();
  const query = search.trim().toLowerCase();
  const visible = apps.filter(
    (app) =>
      (!category || app.category === category) &&
      (!memory || app.memoryBytes <= BigInt(memory) << 20n) &&
      (!storage || app.volumes.length > 0 === (storage === "managed")) &&
      [app.name, app.title, app.description, app.category].join(" ").toLowerCase().includes(query),
  );
  return (
    <>
      {apps.length > 0 && (
        <>
          <div className="filters">
            <TextInput
              id="find-app"
              labelText="Find an app"
              placeholder="Name or description"
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
            <Select id="app-category" labelText="Category" value={category} onChange={(event) => setCategory(event.target.value)}>
              <SelectItem value="" text="All categories" />
              {groups.map((group) => (
                <SelectItem key={group} value={group} text={group} />
              ))}
            </Select>
            <Select id="app-memory" labelText="Memory limit (MiB)" value={memory} onChange={(event) => setMemory(event.target.value)}>
              <SelectItem value="" text="Any memory" />
              {[128, 256, 512, 1024].map((limit) => (
                <SelectItem key={limit} value={String(limit)} text={"Up to " + limit} />
              ))}
            </Select>
            <Select id="app-volumes" labelText="Storage" value={storage} onChange={(event) => setStorage(event.target.value)}>
              <SelectItem value="" text="Any storage" />
              <SelectItem value="managed" text="Managed volumes" />
              <SelectItem value="none" text="No volumes" />
            </Select>
          </div>
          <div className="actions actions--start">
            <p role="status">
              {visible.length} of {apps.length} apps
            </p>
            {(search || category || memory || storage) && (
              <Button
                size="md"
                kind="ghost"
                onClick={() => {
                  setSearch("");
                  setCategory("");
                  setMemory("");
                  setStorage("");
                }}
              >
                Clear filters
              </Button>
            )}
          </div>
        </>
      )}
      <Rows
        label="Apps"
        rows={visible}
        id={(app) => app.name}
        empty={apps.length ? "No matches. Try another category or raise the memory limit." : "The catalog is empty."}
        columns={[
          {
            title: "Name",
            cell: (app) => {
              const Icon = icons[app.category] ?? Application;
              return (
                <>
                  <Icon aria-hidden="true" size={20} />{" "}
                  <a href={app.homepage} target="_blank" rel="noreferrer">
                    {app.title}
                  </a>
                  {app.category && <div>{app.category}</div>}
                </>
              );
            },
          },
          {
            title: "What it does",
            cell: (app) => (
              <>
                {app.description}
                <details>
                  <summary>Requirements for {app.title}</summary>
                  <Requirements app={app} />
                </details>
              </>
            ),
          },
          ...(showCatalog ? [{ title: "Catalog", cell: (app: App) => (app.catalog ? `${app.catalog}, not checked` : "Firekeeper") }] : []),
          { title: "Version", cell: (app) => app.version },
          { title: "Memory", cell: (app) => bytes(app.memoryBytes) },
          { title: "Install", cell: (app) => <Install app={app} places={places} /> },
        ]}
      />
    </>
  );
}
function Requirements({ app }: { app: App }) {
  return (
    <>
      <Facts
        narrow
        facts={[
          ["Runtime", app.architectures.length ? "Linux " + app.architectures.join(" or ") + ", Docker or Podman" : "Check platforms with the publisher."],
          ["CPU", app.cpuLimit ? app.cpuLimit + " CPUs" : "Shared"],
          ["Volumes", app.volumes.join(", ") || "None"],
          ["Backup", app.volumes.length ? "Select a target for nightly backups. Plan space for your data." : "No managed data"],
          ["Access", ["Internet and the same stack", ...app.rights].join(". ")],
          ["Updates", "Pinned images. Review changes before applying."],
          ["Related apps", app.companions.join(", ")],
        ]}
      />
      {app.notes && <p>{app.notes}</p>}
    </>
  );
}

export function Updates({ updates, refresh }: { updates: AppUpdate[]; refresh: () => void }) {
  return (
    <Section title="Application updates">
      {updates
        .filter(({ error }) => error)
        .map((update) => (
          <Notice key={update.stack} kind="error" title={`The update of ${update.title} in ${update.stack} failed`} text={update.error} />
        ))}
      <Rows
        label="Updates"
        rows={updates}
        id={(update) => `${update.stack}/${update.app}`}
        empty=""
        columns={[
          { title: "App", cell: (update) => update.title },
          { title: "Stack", cell: (update) => <Link to={`/stacks/${update.stack}`}>{update.stack}</Link> },
          { title: "Version", cell: (update) => `${update.from} to ${update.to}` },
          {
            title: "State",
            cell: (update) => (
              <>
                <State tone={updateTones[update.state]} text={word(UpdateState, update.state)} />
                {update.starts && (
                  <p>
                    {localTime(update.starts)} to {localTime(update.ends)}
                  </p>
                )}
              </>
            ),
          },
          {
            title: "Update",
            cell: (update) => (
              <Update key={JSON.stringify([update.to, update.images, update.newRights, String(update.revision)])} update={update} refresh={refresh} />
            ),
          },
        ]}
      />
    </Section>
  );
}

const updateTones: Record<UpdateState, Tone> = {
  [UpdateState.SCHEDULED]: "active",
  [UpdateState.CANCELED]: "quiet",
  [UpdateState.UNSPECIFIED]: "unknown",
  [UpdateState.AVAILABLE]: "quiet",
  [UpdateState.BACKING_UP]: "active",
  [UpdateState.STARTING]: "active",
  [UpdateState.RETURNING]: "active",
  [UpdateState.SUCCEEDED]: "good",
  [UpdateState.FAILED]: "bad",
};

/** One box for each right, so nobody agrees to a list without a look at it. */
function Rights({ rights, agreed, setAgreed }: { rights: string[]; agreed: string[]; setAgreed: (agreed: string[]) => void }) {
  if (rights.length === 0) return null;
  return (
    <CheckboxGroup legendText="This app asks for more access than others. Agree to each line, or do not continue.">
      {rights.map((right) => (
        <Checkbox
          key={right}
          id={right}
          labelText={right}
          checked={agreed.includes(right)}
          onChange={(_, { checked }) => setAgreed(checked ? [...agreed, right] : agreed.filter((other) => other !== right))}
        />
      ))}
    </CheckboxGroup>
  );
}

const agreesTo = (rights: string[], agreed: string[]) => rights.every((right) => agreed.includes(right));

function useWindow(id: string) {
  const [scheduled, setScheduled] = useState(false);
  const [startAt, setStartAt] = useState("");
  const [until, setUntil] = useState("");

  const ready = !scheduled || (Date.parse(startAt) < Date.parse(until) && Date.parse(until) > Date.now());
  const request = () => ({
    starts: scheduled ? timestampFromDate(new Date(startAt)) : undefined,
    ends: scheduled ? timestampFromDate(new Date(until)) : undefined,
  });
  return {
    ready,
    scheduled,
    request,
    fields: (
      <>
        {" "}
        <Checkbox id={id} labelText="Schedule a maintenance window" checked={scheduled} onChange={(_, value) => setScheduled(value.checked)} />
        {scheduled && (
          <>
            <label>
              Start in local time
              <input type="datetime-local" value={startAt} onChange={(e) => setStartAt(e.target.value)} />
            </label>
            <label>
              End in local time
              <input type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)} />
            </label>
            <p>The image must start deploying in this window. Health checks and recovery can continue afterward.</p>
          </>
        )}
      </>
    ),
  };
}

export function Batch({ updates, refresh }: { updates: AppUpdate[]; refresh: () => void }) {
  const [selected, select] = useState<AppUpdate[]>([]);
  const [status, setStatus] = useState("");
  const window = useWindow("schedule-batch");
  const eligible = updates.filter(
    (u) => u.state === UpdateState.AVAILABLE && !u.major && !u.withoutBackup && !u.readOnly && !u.newRights.length && Object.keys(u.images).length,
  );
  const unchanged = selected.every((u) =>
    eligible.some(
      (i) => i.stack === u.stack && i.app === u.app && i.to === u.to && i.revision === u.revision && JSON.stringify(i.images) === JSON.stringify(u.images),
    ),
  );
  const apply = async () => {
    const times = window.request();
    let confirmed = 0;
    try {
      for (const u of selected) {
        await change((change) =>
          catalog.startUpdate({ change, stack: u.stack, app: u.app, to: u.to, revision: u.revision, images: u.images, ...times }, deadline()),
        );
        confirmed++;
      }
      setStatus(confirmed + " approvals accepted. Check each stack for the outcome.");
    } catch (error) {
      setStatus(confirmed + " confirmed. Check " + selected[confirmed].stack + " before continuing. Later requests were not sent. " + messageOf(error));
    }
    select([]);
  };
  return (
    <>
      {status && <p role="status">{status}</p>}
      {(eligible.length >= 2 || selected.length > 0) && (
        <Section title="Review together">
          <p>Choose one update per stack, up to 16. Review major releases, new permissions and unprotected data individually.</p>
          {eligible.map((u) => {
            const checked = selected.some((s) => s.stack === u.stack && s.app === u.app);
            const disabled = !checked && (selected.length >= 16 || selected.some((s) => s.stack === u.stack));
            return (
              <Checkbox
                key={u.stack + "/" + u.app}
                id={"batch-" + u.stack + "-" + u.app}
                checked={checked}
                disabled={disabled}
                labelText={u.stack + " / " + u.title + " to " + u.to}
                onChange={(_, v) => select(v.checked ? [...selected, u] : selected.filter((s) => s.stack !== u.stack))}
              />
            );
          })}
          {!unchanged && <p>The selection changed. Clear it and review the new offers.</p>}
          <div className="actions actions--start">
            <Confirm
              label="Review selected"
              title={"Review " + selected.length + " updates"}
              confirm={window.scheduled ? "Schedule selected" : "Approve selected"}
              disabled={!unchanged || selected.length < 2}
              ready={unchanged && window.ready}
              action={apply}
              done={refresh}
            >
              <p>Each stack runs independently. Firekeeper stops sending requests after the first error.</p>
              {selected.map((u) => (
                <div key={u.stack}>
                  <p>
                    <strong>{u.stack}</strong> {u.title} from {u.from} to {u.to}. {u.stateless ? "No volumes." : "Backup to " + u.backupTarget + " first."}
                  </p>
                  {Object.values(u.images).map((image) => (
                    <p key={image}>
                      <code style={{ overflowWrap: "anywhere" }}>{image}</code>
                    </p>
                  ))}
                </div>
              ))}
              {window.fields}
            </Confirm>
            {selected.length > 0 && (
              <Button kind="ghost" size="md" onClick={() => select([])}>
                Clear selection
              </Button>
            )}
          </div>
        </Section>
      )}
    </>
  );
}

function Update({ update, refresh }: { update: AppUpdate; refresh: () => void }) {
  const [agreed, setAgreed] = useState<string[]>([]);
  const window = useWindow("schedule-" + update.stack + "-" + update.app);
  if (!update.readOnly && update.state === UpdateState.SCHEDULED) {
    return (
      <Confirm
        label="Cancel schedule"
        title={"Cancel the update of " + update.stack + "?"}
        confirm="Cancel update"
        action={() => change((change) => catalog.cancelUpdate({ change, stack: update.stack, scheduleId: update.scheduleId }, deadline()))}
        done={refresh}
      >
        <p>The current version keeps running. Only the pending approval is removed.</p>
      </Confirm>
    );
  }
  if (update.readOnly || (update.state !== UpdateState.AVAILABLE && (update.state !== UpdateState.FAILED || !Object.keys(update.images).length))) return null;
  const start = () =>
    change((id) =>
      catalog.startUpdate(
        {
          change: id,
          stack: update.stack,
          app: update.app,
          to: update.to,
          withoutBackup: update.withoutBackup,
          agreedRights: agreed,
          images: update.images,
          revision: update.revision,
          acceptMajor: update.major,
          ...window.request(),
        },
        deadline(),
      ),
    );
  return (
    <Confirm
      label="Update"
      title={`Update ${update.title} in ${update.stack}`}
      confirm={window.scheduled ? "Schedule update" : "Update"}
      danger={update.withoutBackup || update.major}
      ready={agreesTo(update.newRights, agreed) && window.ready}
      action={start}
      done={refresh}
    >
      {Object.entries(update.images).map(([name, image]) => (
        <p key={name}>
          {name} <code style={{ overflowWrap: "anywhere" }}>{image}</code>
        </p>
      ))}
      {update.stateless ? (
        <p>This stack has no volumes. Firekeeper starts the new image and checks its health.</p>
      ) : update.withoutBackup ? (
        <p>This stack has no backups. If the new version fails, the old version comes back, but changes to its data stay.</p>
      ) : (
        <p>Firekeeper backs up the stack first. If the new version does not become healthy, the old version and its data come back.</p>
      )}
      {update.major && (
        <p>
          {update.to} is a new major version, so the app can work differently.{" "}
          <a href={update.homepage} target="_blank" rel="noreferrer">
            Read what changed
          </a>{" "}
          first.
        </p>
      )}
      {!update.major && !update.withoutBackup && window.fields}
      <Rights rights={update.newRights} agreed={agreed} setAgreed={setAgreed} />
    </Confirm>
  );
}

/** The new passwords exist only here, so the dialog closes only when the user says so. */
interface Installed {
  stack: string;
  node: string;
  notes: string;
  warnings: string[];
  passwords: [string, string][];
}

function Install({ app, places }: { app: App; places: Places }) {
  const shortName = app.name.slice(app.name.lastIndexOf("/") + 1);
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const [stack, setStack] = useState(shortName);
  const [node, setNode] = useState("");
  const [host, setHost] = useState("");
  const [target, setTarget] = useState("");
  const [installed, setInstalled] = useState<Installed>();
  const [preview, setPreview] = useState<CatalogServiceDraftResponse>();
  const [accepted, setAccepted] = useState("");
  const [agreed, setAgreed] = useState<string[]>([]);
  const { run, running, status } = useAction(() => {});
  const close = () => {
    setOpen(false);
    setInstalled(undefined);
    setPreview(undefined);
    setAccepted("");
    setAgreed([]);
    button.current?.focus();
  };
  const install = () =>
    run("Install", async () => {
      const draft = await catalog.draft({ app: app.name, stack, node, host, backupTarget: target }, deadline());
      if (preview && draft.manifest !== preview.manifest) {
        setPreview(draft);
        throw new Error("The manifest changed. Review the updated preview and try again.");
      }
      if (!agreesTo(draft.rights, agreed)) throw new Error("The app asks for other access than before. Load the page again.");
      const readable = draft.existingSecrets.join(", ");
      if (readable && readable !== accepted) return setAccepted(readable);
      setInstalled({ stack, notes: draft.notes, ...(await apply(draft)) });
    });
  const field = `${app.name}-`;
  return (
    <>
      <Button ref={button} kind="ghost" size="md" aria-label={`Install ${app.title}`} disabled={places.nodes.length === 0} onClick={() => setOpen(true)}>
        Install
      </Button>
      {open && (
        <Modal
          open
          modalHeading={installed ? `${app.title} starts on ${installed.node}` : `Install ${app.title}`}
          primaryButtonText={installed ? "Done" : "Install"}
          secondaryButtonText={installed ? undefined : "Cancel"}
          primaryButtonDisabled={running || !stack || (app.needsHost && !host) || !agreesTo(app.rights, agreed)}
          preventCloseOnClickOutside
          onRequestClose={close}
          onRequestSubmit={installed ? close : install}
        >
          <div className="stack">
            {installed ? (
              <Result installed={installed} />
            ) : (
              <>
                {app.catalog && (
                  <p>
                    Nobody checked this app of the catalog {app.catalog}. Install it only if you trust the author. It can reach the internet
                    {app.rights.length === 0 && ", but not your local network"}.
                  </p>
                )}
                {accepted && (
                  <Notice
                    kind="warning"
                    title="The app can read secrets that exist already"
                    text={`${accepted}. Install again to agree, or choose another name for the stack.`}
                  />
                )}
                <fieldset
                  disabled={running}
                  className="stack"
                  onChange={() => {
                    setPreview(undefined);
                    setAccepted("");
                  }}
                >
                  <TextInput
                    id={`${field}stack`}
                    labelText="Stack"
                    helperText="A new name, or a stack that gets this app too."
                    value={stack}
                    onChange={(event) => setStack(event.target.value)}
                    data-modal-primary-focus
                  />
                  <Select id={`${field}node`} labelText="Node" value={node} onChange={(event) => setNode(event.target.value)}>
                    <SelectItem value="" text="Firekeeper chooses" />
                    {places.nodes.map((name) => (
                      <SelectItem key={name} value={name} text={name} />
                    ))}
                  </Select>
                  {app.hasPage && (
                    <TextInput
                      id={`${field}host`}
                      labelText={app.needsHost ? "Address" : "Address (optional)"}
                      placeholder={`${shortName}.local`}
                      helperText="The name for the browser. The router must run on one node."
                      value={host}
                      onChange={(event) => setHost(event.target.value)}
                    />
                  )}
                  <Select id={`${field}target`} labelText="Backup every night" value={target} onChange={(event) => setTarget(event.target.value)}>
                    <SelectItem value="" text={places.targets.length > 0 ? "As the stack has it now" : "No backup target yet"} />
                    {places.targets.map((name) => (
                      <SelectItem key={name} value={name} text={`To ${name}`} />
                    ))}
                  </Select>
                </fieldset>
                <Button
                  size="md"
                  kind="tertiary"
                  disabled={running || !stack || (app.needsHost && !host)}
                  onClick={() =>
                    run("Preview", async () => {
                      setPreview(await catalog.draft({ app: app.name, stack, node, host, backupTarget: target }, deadline()));
                    })
                  }
                >
                  Preview manifest
                </Button>
                {preview && (
                  <>
                    <p>Memory limit: {bytes(app.memoryBytes)}</p>
                    <Requirements app={app} />
                    <pre>{preview.manifest}</pre>
                  </>
                )}
                <Rights rights={app.rights} agreed={agreed} setAgreed={setAgreed} />
              </>
            )}
            {status}
          </div>
        </Modal>
      )}
    </>
  );
}

function Result({ installed }: { installed: Installed }) {
  return (
    <>
      {installed.notes && <p>{installed.notes}</p>}
      {installed.warnings.map((warning) => (
        <Notice key={warning} kind="warning" title="Warning" text={warning} />
      ))}
      {installed.passwords.length > 0 && (
        <>
          <p>Keep these passwords now. Firekeeper does not show them again.</p>
          <Facts facts={installed.passwords.map(([name, value]) => [name, <code key={name}>{value}</code>])} />
        </>
      )}
      <Link to={`/stacks/${installed.stack}`}>Show the stack {installed.stack}</Link>
    </>
  );
}

/** Saves the new secrets before the stack that needs them. */
async function apply(draft: CatalogServiceDraftResponse): Promise<Pick<Installed, "node" | "warnings" | "passwords">> {
  const passwords = draft.missingSecrets.map((name): [string, string] => [name, newPassword()]);
  for (const [name, value] of passwords) await change((id) => secrets.set({ change: id, name, value: new TextEncoder().encode(value) }, deadline()));
  try {
    const plan = (await stacks.plan({ manifest: draft.manifest }, deadline())).stacks[0];
    await change((id) =>
      stacks.apply({ change: id, manifest: draft.manifest, revisions: { [plan.stack]: plan.revision }, nodes: { [plan.stack]: plan.node } }, deadline()),
    );
    return { node: plan.node, warnings: plan.warnings, passwords };
  } catch (failure) {
    // The controller keeps a secret that a stack uses, such as after a lost reply.
    for (const [name] of passwords) await change((id) => secrets.remove({ change: id, name }, deadline())).catch(() => {});
    throw failure;
  }
}

function newPassword(): string {
  const letters = "abcdefghijkmnpqrstuvwxyz23456789";
  return Array.from(crypto.getRandomValues(new Uint8Array(26)), (value) => letters[value % letters.length]).join("");
}
