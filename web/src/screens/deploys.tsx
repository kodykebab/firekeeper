import { Button } from "@carbon/react";
import { timestampMs } from "@bufbuild/protobuf/wkt";
import { useEffect, useState } from "react";

import { type Commit, type Deploy, DeployState } from "../gen/firekeeper/v1/deploy_pb";
import type { Workload } from "../gen/firekeeper/v1/common_pb";
import { change, deadline, deploys as service } from "../api";
import { Notice, useNow } from "../live";
import { Command, Confirm, Rows, Section, useAction } from "../parts";
import { broken, State } from "../status";
import { localTime, short } from "../words";
import { BuildLog } from "./logs";
import { Repository } from "./repository";
import { targetOf } from "./workload";

/** The start of the digest is enough to tell two versions apart. */
const version = (image: string) => image.split("@sha256:")[1]?.slice(0, 12) ?? image;

interface DeploymentsProps {
  workload: Workload;
  deploys: Deploy[];
  pullTests: Deploy[];
  pullRequestsProblem: string;
  commit?: Commit;
  warning: string;
  refresh: () => void;
}

/** Every build of an app with its log, and the way back to an earlier version. */
export function Deployments({ workload, deploys, pullTests, pullRequestsProblem, commit, warning, refresh }: DeploymentsProps) {
  const name = `${workload.stack}/${workload.name}`;
  const building = deploys.find(({ state }) => state === DeployState.RUNNING);
  const [shownId, setShownId] = useState("");
  // The log of a new build opens on its own and stays after the end.
  useEffect(() => {
    if (building) setShownId(building.id);
  }, [building?.id]);
  const shownTest = pullTests.find(({ id }) => id === shownId);
  const shown = shownTest ?? deploys.find(({ id }) => id === shownId);
  return (
    <>
      <Section title="Source">
        {commit ? (
          <Repository workload={workload} commit={commit} refresh={refresh} />
        ) : (
          <>
            <p>Run this command in the directory of the app to deploy a new version.</p>
            <Command text={`fk deploy ${name}`} />
          </>
        )}
      </Section>
      {broken(workload) && deploys.some((deploy) => deploy.current && deploy.beforeDeploy === "succeeded") && (
        <Notice kind="warning" title="The pre-deploy command succeeded" text="The app has a problem. Check for database changes before retrying. Rolling back the image cannot undo them." />
      )}
      {shown && <Build key={shown.id} deploy={shown} test={!!shownTest} close={() => setShownId("")} refresh={refresh} />}
      {pullRequestsProblem && <Notice kind="warning" title="Cannot test pull requests" text={pullRequestsProblem} />}
      {pullTests.length > 0 && (
        <Section title="Pull request tests">
          <Rows
            label="Pull request tests"
            rows={pullTests}
            id={(test) => test.id}
            empty=""
            columns={[
              { title: "Pull request", cell: ({ commit }) => commit && (
                <a href={`https://github.com/${commit.repository}/pull/${commit.pullRequest}`} target="_blank" rel="noreferrer">#{commit.pullRequest}</a>
              ) },
              { title: "Source", cell: (test) => <DeploymentSource deploy={test} /> },
              { title: "State", cell: (test) => {
                if (test.state === DeployState.SUCCEEDED) return <State tone="good" text="Passed" />;
                if (test.state === DeployState.RUNNING) return <State tone="active" text="Testing" />;
                return <DeploymentState deploy={test} />;
              } },
              { title: "Action", cell: (test) => (
                <Button size="md" kind="ghost" disabled={test === shown} onClick={() => setShownId(test.id)}>Show log</Button>
              ) },
            ]}
          />
        </Section>
      )}
      <Section title="History">
        <Rows
          label="Deployments"
          rows={deploys}
          id={(deploy) => deploy.id}
          empty="This app has no version yet."
          columns={[
            { title: "State", cell: (deploy) => <DeploymentState deploy={deploy} /> },
            { title: "Source", cell: (deploy) => <DeploymentSource deploy={deploy} /> },
            { title: "Version", cell: (deploy) => (deploy.image ? <code title={deploy.image}>{version(deploy.image)}</code> : "-") },
            { title: "Started", cell: (deploy) => localTime(deploy.at) },
            { title: "By", cell: (deploy) => deploy.commit?.author || deploy.actor },
            {
              title: "Action",
              cell: (deploy) => (
                <div className="actions actions--start">
                  <Button size="md" kind="ghost" disabled={deploy === shown} onClick={() => setShownId(deploy.id)}>
                    Show log
                  </Button>
                  {deploy.canRollBack && (
                    <Confirm
                      label="Roll back"
                      title={`Roll ${name} back to ${version(deploy.image)}?`}
                      confirm="Roll back"
                      action={() => change((id) => service.rollback({ change: id, target: targetOf(workload), image: deploy.image }, deadline()))}
                      done={refresh}
                    >
                      <p>The workload runs the version of {localTime(deploy.at)} again. Its configuration and its data stay as they are now.</p>
                      {warning && <Notice kind="warning" title="Warning" text={warning} />}
                    </Confirm>
                  )}
                </div>
              ),
            },
          ]}
        />
      </Section>
    </>
  );
}

function Build({ deploy, test, close, refresh }: { deploy: Deploy; test: boolean; close: () => void; refresh: () => void }) {
  const now = useNow();
  const { run, running, status } = useAction(refresh);
  const active = deploy.state === DeployState.RUNNING;
  const end = active ? now : deploy.endedAt && timestampMs(deploy.endedAt);
  const facts = [localTime(deploy.at), deploy.node && `on ${deploy.node}`, end && `${active ? "for" : "took"} ${short(end - timestampMs(deploy.at!))}`];
  return (
    <Section
      title={test ? "Test log" : deploy.beforeDeploy === "running" ? "Running the pre-deploy command" : active ? "Building now" : "Build log"}
      action={
        active && !deploy.beforeDeploy ? (
          <Button size="md" kind="danger--ghost" disabled={running} onClick={() => run("Stop", () => service.stopDeploy({ deployId: deploy.id }, deadline()))}>
            {test ? "Stop tests" : "Stop build"}
          </Button>
        ) : (
          <Button size="md" kind="ghost" onClick={close}>
            Close log
          </Button>
        )
      }
    >
      <p>{facts.filter(Boolean).join(", ")}</p>
      {status}
      <BuildLog deployId={deploy.id} running={active} ended={refresh} />
    </Section>
  );
}

export function DeploymentState({ deploy }: { deploy: Deploy }) {
  switch (deploy.state) {
    case DeployState.RUNNING:
      return <State tone="active" text={deploy.beforeDeploy === "running" ? "Running pre-deploy command" : "Building"} />;
    case DeployState.FAILED:
      return <State tone="bad" text="Failed" detail={deploy.problem} />;
    case DeployState.STOPPED:
      return <State tone="quiet" text="Stopped" detail={deploy.problem} />;
    case DeployState.INTERRUPTED:
      return <State tone="unknown" text="Interrupted" detail={deploy.problem || "The caller or the controller went away."} />;
    default:
      return <State tone={deploy.current ? "good" : "quiet"} text={deploy.current ? "Current version" : "Earlier version"} detail={deploy.beforeDeploy === "succeeded" ? "Pre-deploy command succeeded" : undefined} />;
  }
}

export function DeploymentSource({ deploy: { commit } }: { deploy: Deploy }) {
  if (!commit) return "From a computer";
  const address = `https://github.com/${commit.repository}`;
  return (
    <>
      <a href={`${address}/commit/${commit.id}`} target="_blank" rel="noreferrer">
        {commit.id.slice(0, 7)}
      </a>{" "}
      {commit.title}
    </>
  );
}
