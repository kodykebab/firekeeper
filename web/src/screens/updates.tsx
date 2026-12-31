import { Button } from "@carbon/react";
import { Link } from "react-router";
import { events, catalog, change, deadline, ifAllowed } from "../api";
import { type RegistryImage } from "../gen/firekeeper/v1/catalog_pb";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section, useAction } from "../parts";
import { localTime } from "../words";
import { EventRows } from "./activity";
import { Batch, Updates } from "./apps";

const load = async () => {
  const [list, recent] = await Promise.all([catalog.listUpdates({}, deadline()), ifAllowed(events.list({ page: { limit: 100 } }, deadline()))]);
  return { updates: list.updates, images: list.images, history: recent?.events.filter((e) => e.kind.startsWith("app.")) };
};

export function UpdatesScreen() {
  const live = useLive(load);
  return (
    <Screen title="Updates" live={live}>
      <p>Review available versions before changing a stack. GitHub builds and previews follow their deployment settings.</p>
      <Loaded live={live}>
        {({ updates, images, history }) => (
          <>
            {updates.length > 0 && <Updates updates={updates} refresh={live.refresh} />}
            <Batch updates={updates} refresh={live.refresh} />
            <Section title="Registry images">
              <p>
                A check sends the image repository name to Docker Hub or GitHub Container Registry. It reads public tags and checks Linux architecture support.
                Your containers keep running.
              </p>
              <Rows
                label="Registry images"
                rows={images}
                id={(i) => i.stack + "/" + i.workload}
                empty={
                  <>
                    No registry images to check. <Link to="/apps">Browse the catalog</Link>
                  </>
                }
                columns={[
                  {
                    title: "Workload",
                    cell: (i) => (
                      <Link to={"/stacks/" + i.stack}>
                        {i.stack}/{i.workload}
                      </Link>
                    ),
                  },
                  {
                    title: "Installed",
                    cell: (i) => (
                      <>
                        <code>{i.current.split("@")[0]}</code>
                        <p>{i.architecture}</p>
                      </>
                    ),
                  },
                  { title: "Last check", cell: (i) => (i.checkedAt ? localTime(i.checkedAt) : "Unchecked") },
                  {
                    title: "Available",
                    cell: (i) =>
                      i.problem ||
                      (i.candidate ? (
                        <>
                          <code>{i.candidate.split("@")[0]}</code>
                          {i.major && <p>Major version. Review compatibility.</p>}
                          <details>
                            <summary>Image digest</summary>
                            <code>{i.candidate.split("@")[1]}</code>
                          </details>
                          {i.releases && (
                            <a href={i.releases} target="_blank" rel="noreferrer">
                              Release information
                            </a>
                          )}
                        </>
                      ) : i.checkedAt ? (
                        "No newer matching tag"
                      ) : (
                        "Check for releases"
                      )),
                  },
                  { title: "Review", cell: (i) => (i.canCheck ? <Check image={i} refresh={live.refresh} /> : "Admin only") },
                ]}
              />
            </Section>
            <Section title="Recent update history" action={<Link to="/activity">All activity</Link>}>
              <EventRows events={history} empty="No update events in the last 100 entries." />
            </Section>
          </>
        )}
      </Loaded>
    </Screen>
  );
}

function Check({ image, refresh }: { image: RegistryImage; refresh: () => void }) {
  const action = useAction(refresh);
  return (
    <>
      <Button
        size="md"
        kind="ghost"
        disabled={action.running}
        aria-label={"Check " + image.stack + "/" + image.workload}
        onClick={() =>
          action.run("Checking", () =>
            change((change) => catalog.checkImage({ change, stack: image.stack, workload: image.workload, current: image.current }, deadline())),
          )
        }
      >
        Check
      </Button>
      {action.status}
    </>
  );
}
