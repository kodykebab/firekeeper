import { Button, TextInput } from "@carbon/react";
import { useState } from "react";

import { catalog, change, deadline } from "./api";
import type { Catalog } from "./gen/firekeeper/v1/catalog_pb";
import { Confirm, Rows, Section, useAction } from "./parts";
import { State } from "./status";
import { localTime } from "./words";

/** The catalogs that other people keep. */
export function Catalogs({ catalogs, refresh }: { catalogs: Catalog[]; refresh: () => void }) {
  const { run, running, status } = useAction(refresh);
  const download = ({ name, url }: Catalog) => run("Download the catalog", () => change((id) => catalog.setCatalog({ change: id, name, url }, deadline())));
  return (
    <Section title="Other catalogs" action={<AddCatalog refresh={refresh} />}>
      {status}
      <Rows
        label="Other catalogs"
        rows={catalogs}
        id={(one) => one.name}
        empty="Other people keep catalogs too. Nobody checks their apps."
        columns={[
          { title: "Name", cell: (one) => one.name },
          { title: "Apps", cell: (one) => one.apps },
          { title: "State", cell: (one) => (one.problem ? <State tone="bad" text={one.problem} /> : <State tone="good" text="Works" />) },
          { title: "Last download", cell: (one) => localTime(one.triedAt) },
          {
            title: "Actions",
            cell: (one) => (
              <div className="actions actions--start">
                <Button kind="ghost" size="md" disabled={running} onClick={() => download(one)}>
                  Download now
                </Button>
                <Confirm
                  label="Remove"
                  title={`Remove the catalog ${one.name}?`}
                  confirm="Remove"
                  danger
                  kind="danger--ghost"
                  action={() => change((id) => catalog.removeCatalog({ change: id, name: one.name }, deadline()))}
                  done={refresh}
                >
                  <p>Its installed apps continue to run, and get no more updates.</p>
                </Confirm>
              </div>
            ),
          },
        ]}
      />
    </Section>
  );
}

function AddCatalog({ refresh }: { refresh: () => void }) {
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const add = async () => {
    await change((id) => catalog.setCatalog({ change: id, name: name.trim(), url: url.trim() }, deadline()));
    setName("");
    setUrl("");
  };
  return (
    <Confirm label="Add catalog" title="Add a catalog" confirm="Add" action={add} done={refresh}>
      <p>Nobody checks these apps. They can reach the internet, but not the files of the node. An app that needs your local network or an open port asks you first.</p>
      <TextInput id="catalog-name" labelText="Name" placeholder="friends" autoComplete="off" value={name} onChange={(event) => setName(event.target.value)} data-modal-primary-focus />
      <TextInput id="catalog-url" labelText="URL" placeholder="https://example.com/apps.tar.gz" helperText="An archive with files apps/NAME.yaml, such as the archive of a Git repository." autoComplete="off" value={url} onChange={(event) => setUrl(event.target.value)} />
    </Confirm>
  );
}
