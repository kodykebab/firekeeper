import { Button, Select, SelectItem, TextArea, TextInput } from "@carbon/react";
import { useState } from "react";
import { Link, useNavigate } from "react-router";

import type { InspectResponse } from "../gen/firekeeper/v1/github_pb";
import { PlannedChange } from "../gen/firekeeper/v1/stack_pb";
import { clusterAdmin, deadline, github, nodes, stacks } from "../api";
import { applyNow, type DatabaseChoice, DatabaseFields, databaseNames, databasesFor, useTargets } from "../databases";
import { Loaded, useLive } from "../live";
import { Command, Screen, Section, useAction } from "../parts";
import type { ComposeSource } from "./import";
import { workloadPath } from "./workload";

interface Source {
  repository: string;
  branch: string;
  directory: string;
}

/** The answer belongs to one source, so another repository needs another look. */
interface Found {
  source: Source;
  app: InspectResponse;
}

export function NewAppScreen() {
  const live = useLive(clusterAdmin);
  return (
    <Screen title="New app" live={live}>
      <Loaded live={live}>
        {(admin) => (
          <>
            <Section title="Choose a source">
              <p>Start with <Link to="/apps">a catalog app</Link> or <Link to="/apply">a manifest</Link>. You need an approved node online and admin access to the target.</p>
              {!admin && <p>Ask a cluster admin to connect a GitHub repository or invite a node.</p>}
            </Section>
            {admin && <FromSource />}
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function FromSource() {
  const [source, setSource] = useState<Source>({ repository: "", branch: "", directory: "" });
  const [found, setFound] = useState<Found>();
  const { run, running, error, status } = useAction(() => {});
  const look = (wanted: Source) =>
    run("Look at the repository", async () => {
      setFound(undefined);
      const cleaned = { repository: repositoryName(wanted.repository), branch: wanted.branch.trim(), directory: wanted.directory.trim().replace(/^\.?\/+|\/+$/g, "") };
      setSource(cleaned);
      if (!cleaned.repository) throw new Error("Enter a repository, such as owner/name.");
      setFound({ source: cleaned, app: await github.inspect(cleaned, deadline()) });
    });
  const field = (id: keyof Source) => ({
    id: `source-${id}`,
    value: source[id],
    onChange: (event: { target: { value: string } }) => {
      setSource({ ...source, [id]: event.target.value });
      setFound(undefined);
    },
  });
  const buildable = found && (found.app.hasDockerfile || found.app.functions || found.app.language);
  return (
    <Section title="From GitHub">
      <form
        className="form"
        onSubmit={(event) => {
          event.preventDefault();
          look(source);
        }}
      >
        <TextInput {...field("repository")} labelText="Repository on GitHub" placeholder="owner/name" helperText="Firekeeper deploys its newest commit, and later each new one." />
        <div className="form__pair">
          <TextInput {...field("branch")} labelText="Branch (optional)" helperText="Without it, the default branch." />
          <TextInput {...field("directory")} labelText="Directory (optional)" helperText="For a repository with more than one app." />
        </div>
        <div className="actions">
          <Button type="submit" size="md" kind={buildable ? "tertiary" : "primary"} disabled={running}>
            Look at the repository
          </Button>
        </div>
        {status}
        {/token/.test(error) && <Link to="/settings">Open the settings to add a token</Link>}
      </form>
      {found && !buildable && <NothingToBuild found={found} choose={(directory) => look({ ...found.source, directory })} />}
      {found && buildable && <AppForm key={JSON.stringify(found.source)} found={found} />}
      {!found && (
        <Section title="From this computer">
          <p>An app that is not on GitHub needs the command line. Run this in its directory:</p>
          <Command text="fk deploy NAME/web --memory 512Mi" />
        </Section>
      )}
    </Section>
  );
}

const repositoryName = (text: string) => text.trim().replace(/^https?:\/\/github\.com\//, "").replace(/(\.git)?\/*$/, "");

function NothingToBuild({ found, choose }: { found: Found; choose: (directory: string) => void }) {
  const { app } = found;
  return (
    <Section title="There is nothing to build here">
      <p>Firekeeper found no Dockerfile and no file of a language that it knows. {app.directories.length > 0 && "Is the app in one of these directories?"}</p>
      <UseCompose found={found} />
      <div className="actions">
        {app.directories.map((directory) => (
          <Button key={directory} size="md" kind="tertiary" onClick={() => choose(directory)}>
            {directory}
          </Button>
        ))}
      </div>
    </Section>
  );
}

function UseCompose({ found: { app, source } }: { found: Found }) {
  if (!app.compose) return null;
  const state: { compose: ComposeSource } = { compose: { ...source, content: app.compose.content } };
  return (
    <p>
      The repository also has {app.compose.name}. <Link to="/apply" state={state}>Import the whole file</Link> to get all its services. Many of these files are only for development, so check it first.
    </p>
  );
}

function AppForm({ found }: { found: Found }) {
  const { app, source } = found;
  const navigate = useNavigate();
  const nodeNames = useLive(async () => (await nodes.list({}, deadline())).nodes.map(({ name }) => name)).data ?? [];
  const targets = useTargets();
  const [name, setName] = useState(stackName(source.repository));
  const [port, setPort] = useState(app.port ? String(app.port) : "");
  const [memory, setMemory] = useState(`${app.memoryMib}Mi`);
  const [node, setNode] = useState("");
  const [host, setHost] = useState("");
  const [command, setCommand] = useState("");
  const [commandTimeout, setCommandTimeout] = useState("");
  const [workflows, setWorkflows] = useState("");
  const [statuses, setStatuses] = useState("");
  const [timeout, setTimeoutText] = useState("");
  const [tests, setTests] = useState<Tests>({ commands: "", image: "" });
  const [choice, setChoice] = useState<DatabaseChoice>({ databases: app.needs.map(({ database }) => database) });
  const { run, running, status } = useAction(() => {});
  const deploy = () =>
    run("Deploy", async () => {
      if (host && !port) throw new Error("An address needs the port of the app.");
      if (!tests.commands.trim() !== !tests.image.trim()) throw new Error("Tests need both the commands and an image.");
      const beforeDeploy = command.trim() ? { run: lines(command), timeout: commandTimeout.trim() || undefined } : undefined;
      const waitFor = workflows.trim() || statuses.trim() ? {
        workflows: workflows.trim() ? lines(workflows) : undefined,
        statuses: statuses.trim() ? lines(statuses) : undefined,
        timeout: timeout.trim() || undefined,
      } : undefined;
      const manifest = manifestOf({ name, port: Number(port), memory, node, host, source, tests, waitFor, beforeDeploy, databases: databaseNames(choice.databases), build: app.hasDockerfile ? "dockerfile" : app.functions ? "functions" : "buildpacks" });
      await applyNow(manifest, databasesFor(choice, targets ?? [], name, workloadName), ({ revision, workloads }) => {
        if (revision > 0n || workloads.some(({ change }) => change !== PlannedChange.CREATE)) throw new Error(`The stack ${name} exists already. Choose another name.`);
      });
      const { stack } = await stacks.get({ name }, deadline());
      navigate(`${workloadPath(stack!.workloads.find((workload) => workload.name === workloadName)!)}?tab=deployments`);
    });
  return (
    <Section title="The app">
      <p>{howToBuild(app)}</p>
      <UseCompose found={found} />
      <form
        className="form"
        onSubmit={(event) => {
          event.preventDefault();
          deploy();
        }}
      >
        <TextInput id="app-name" labelText="Name" helperText="The stack gets this name. Use lowercase letters, digits and hyphens." value={name} onChange={(event) => setName(event.target.value)} />
        <div className="form__pair">
          <TextInput
            id="app-port" labelText={app.port ? "Port" : "Port (optional)"} inputMode="numeric" value={port} onChange={(event) => setPort(event.target.value.replace(/\D/g, ""))}
            helperText={app.hasDockerfile ? "A new version counts as healthy when this port answers." : "The app gets this port in PORT, and a new version counts as healthy when it answers."}
          />
          <TextInput id="app-memory" labelText="Memory limit" helperText="The app cannot use more." value={memory} onChange={(event) => setMemory(event.target.value)} />
        </div>
        <div className="form__pair">
          <TextInput id="app-host" labelText="Address (optional)" placeholder={`${name || "app"}.local`} helperText="The name for the browser. The router must run on one node." value={host} onChange={(event) => setHost(event.target.value.trim())} />
          <Select id="app-node" labelText="Node" value={node} onChange={(event) => setNode(event.target.value)}>
            <SelectItem value="" text="Firekeeper chooses" />
            {nodeNames.map((name) => <SelectItem key={name} value={name} text={name} />)}
          </Select>
        </div>
        <div className="form__pair">
          <TextArea id="app-tests" labelText="Tests (optional)" rows={3} placeholder={"npm ci\nnpm test"} helperText="One command on each line. Firekeeper builds only when all of them succeed." value={tests.commands} onChange={(event) => setTests({ ...tests, commands: event.target.value })} />
          <TextInput id="app-test-image" labelText="Image for the tests" placeholder="node:26" helperText="It needs the tools that the commands use." value={tests.image} onChange={(event) => setTests({ ...tests, image: event.target.value })} />
        </div>
        <div className="form__pair">
          <TextArea id="app-workflows" labelText="Required GitHub workflows (optional)" rows={2} placeholder="ci.yml" helperText="One workflow file per line. Each must pass before deployment." value={workflows} onChange={(event) => setWorkflows(event.target.value)} />
          <TextArea id="app-statuses" labelText="Required commit statuses (optional)" rows={2} placeholder="external-tests" helperText="One status per line. Leave out Firekeeper’s own statuses." value={statuses} onChange={(event) => setStatuses(event.target.value)} />
        </div>
        {(workflows.trim() || statuses.trim()) && (
          <TextInput id="app-github-timeout" labelText="GitHub timeout" placeholder="1h" helperText="After this wait the current version stays. The default is one hour." value={timeout} onChange={(event) => setTimeoutText(event.target.value)} />
        )}
        <div className="form__pair">
          <TextArea id="app-before-deploy" labelText="Pre-deploy command (optional)" rows={3} placeholder={"npm\nrun\nmigrate"} helperText="Enter the executable and each argument on separate lines. The new image gets the app’s secrets and network, without its data volumes." value={command} onChange={(event) => setCommand(event.target.value)} />
          {command.trim() && <TextInput id="app-command-timeout" labelText="Command timeout" placeholder="10m" helperText="The current version stays on failure. Database changes can persist." value={commandTimeout} onChange={(event) => setCommandTimeout(event.target.value)} />}
        </div>
        <DatabaseFields choice={choice} setChoice={setChoice} targets={targets} reasons={Object.fromEntries(app.needs.map(({ database, file }) => [database, file]))} />
        {tests.commands.trim() && choice.databases.length > 0 && <p>Each run of the tests gets an empty database of its own.</p>}
        <p>You can add other variables on the page of the app after this step.</p>
        <div className="actions">
          <Button type="submit" size="md" disabled={running || !name || !memory || !targets}>
            Deploy
          </Button>
        </div>
        {status}
      </form>
    </Section>
  );
}

const workloadName = "web";

function howToBuild(app: InspectResponse): string {
  if (app.hasDockerfile) return "Firekeeper found a Dockerfile and builds the app with it.";
  if (app.functions) return "Firekeeper found functions. Each JavaScript or TypeScript file answers at its own address, such as /hello for hello.js. The container sleeps when nobody uses it.";
  return `Firekeeper found ${app.language} and no Dockerfile, so buildpacks build the app. The first build downloads about 1.7 GB.`;
}

const stackName = (repository: string) => repository.slice(repository.indexOf("/") + 1).toLowerCase().replace(/[^a-z0-9]+/g, "-").slice(0, 32).replace(/^-+|-+$/g, "");

interface Tests {
  /** One on each line. */
  commands: string;
  image: string;
}

const lines = (text: string) => text.split("\n").map((line) => line.trim()).filter(Boolean);

interface NewApp {
  beforeDeploy?: { run: string[]; timeout?: string };
  waitFor?: { workflows?: string[]; statuses?: string[]; timeout?: string };
  name: string;
  port: number;
  memory: string;
  node: string;
  host: string;
  source: Source;
  tests: Tests;
  databases: string[];
  build: "dockerfile" | "functions" | "buildpacks";
}

/** JSON is also YAML, and it needs no quotes by hand. */
function manifestOf({ name, port, memory, node, host, source, tests, waitFor, beforeDeploy, databases, build }: NewApp): string {
  const commands = lines(tests.commands);
  return JSON.stringify({
    apiVersion: "firekeeper/v1",
    kind: "Stack",
    name,
    node: node || undefined,
    workloads: {
      [workloadName]: {
        container: {
          build: {
            github: source.repository,
            wait_for: waitFor,
            before_deploy: beforeDeploy,
            branch: source.branch || undefined,
            directory: source.directory || undefined,
            tests: commands.length > 0 ? { image: tests.image.trim(), run: commands, databases: databases.length > 0 ? databases : undefined } : undefined,
            ...(build !== "dockerfile" && { [build]: true }),
          },
          memory,
          env: build !== "dockerfile" && port ? { PORT: String(port) } : undefined,
        },
        health: port ? { tcp: port } : undefined,
        route: host ? { host, port } : undefined,
        idle: build === "functions" ? { freeze_after: "5m", stop_after: "1h" } : undefined,
      },
    },
  });
}
