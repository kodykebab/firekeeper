import type { Commit, Deploy } from "../gen/firekeeper/v1/deploy_pb";
import type { Workload } from "../gen/firekeeper/v1/common_pb";
import { change, deadline, deploys as service } from "../api";
import { Notice } from "../live";
import { Command, Confirm, Rows, Section } from "../parts";
import { localTime } from "../words";
import { Repository } from "./repository";
import { targetOf } from "./workload";

/** The start of the digest is enough to tell two versions apart. */
const version = (image: string) => image.split("@sha256:")[1]?.slice(0, 12) ?? image;

/** The versions that Firekeeper built. A workload with a ready image has none. */
export function Deploys({ workload, deploys, commit, warning, refresh }: { workload: Workload; deploys: Deploy[]; commit?: Commit; warning: string; refresh: () => void }) {
  if (deploys.length === 0 && workload.image && !commit) return null;
  const name = `${workload.stack}/${workload.name}`;
  return (
    <Section title="Deploys">
      {commit && <Repository workload={workload} commit={commit} refresh={refresh} />}
      <Rows
        label="Deploys"
        rows={deploys}
        id={(deploy) => deploy.image}
        empty="This app has no version yet."
        columns={[
          { title: "Version", cell: (deploy) => <code title={deploy.image}>{version(deploy.image)}</code> },
          { title: "Deployed", cell: (deploy) => localTime(deploy.at) },
          { title: "By", cell: (deploy) => deploy.actor },
          {
            title: "Action",
            cell: (deploy) =>
              deploy.current ? (
                "Current version"
              ) : (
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
              ),
          },
        ]}
      />
      {!commit && (
        <>
          <p>Run this command in the directory of the app to deploy a new version.</p>
          <Command text={`fk deploy ${name}`} />
        </>
      )}
    </Section>
  );
}
