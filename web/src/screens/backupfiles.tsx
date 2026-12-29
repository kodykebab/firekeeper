import { Breadcrumb, BreadcrumbItem, Button, InlineLoading } from "@carbon/react";
import { useEffect, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";

import { type BackupFile, BackupFileKind, type ListBackupFilesResponse } from "../gen/firekeeper/v1/backup_pb";
import { backups, messageOf } from "../api";
import { Notice } from "../live";
import { Command, Rows, Screen, Section, useAction } from "../parts";
import { bytes, localTime } from "../words";

/** The node starts a container for each list and opens the target, which can be in the internet. */
const listTimeoutMs = 120_000;
/** The browser holds the whole file in memory. */
const largestDownload = 1n << 30n;

interface Listing {
  place: string;
  list?: ListBackupFilesResponse;
  error?: string;
}

/** Walks through the directories of one backup. It never loads again by itself. */
export function BackupFilesScreen() {
  const { name = "", id = "" } = useParams();
  const [search] = useSearchParams();
  const path = search.get("path") ?? "";
  const place = `${name}/${id}/${path}`;
  const [loaded, setLoaded] = useState<Listing>();
  useEffect(() => {
    const abort = new AbortController();
    backups.listBackupFiles({ stack: name, backupId: id, path }, { timeoutMs: listTimeoutMs, signal: abort.signal }).then(
      (list) => setLoaded({ place, list }),
      (error) => abort.signal.aborted || setLoaded({ place, error: messageOf(error) }),
    );
    return () => abort.abort();
  }, [name, id, path, place]);
  const listing = loaded?.place === place ? loaded : undefined;
  return (
    <Screen title="Files in a backup">
      <Place stack={name} id={id} path={path} />
      {!listing && <InlineLoading description="The node opens the backup…" />}
      {listing?.error && <Notice kind="error" title="The files cannot be shown" text={listing.error} />}
      {listing?.list && <Files stack={name} id={id} path={path} list={listing.list} />}
    </Screen>
  );
}

const directoryLink = (path: string) => `?${new URLSearchParams({ path })}`;

function Place({ stack, id, path }: { stack: string; id: string; path: string }) {
  const names = path ? path.split("/") : [];
  const steps = [{ name: id, path: "" }, ...names.map((name, index) => ({ name, path: names.slice(0, index + 1).join("/") }))];
  return (
    <Breadcrumb noTrailingSlash aria-label="Place in the backup">
      <BreadcrumbItem>
        <Link to={`/backups/${stack}`}>Backups of {stack}</Link>
      </BreadcrumbItem>
      {steps.map((step, index) => (
        <BreadcrumbItem key={step.path} isCurrentPage={index === steps.length - 1}>
          {index === steps.length - 1 ? step.name : <Link to={directoryLink(step.path)}>{step.name}</Link>}
        </BreadcrumbItem>
      ))}
    </Breadcrumb>
  );
}

function Files({ stack, id, path, list }: { stack: string; id: string; path: string; list: ListBackupFilesResponse }) {
  const { run, running, status } = useAction(() => {});
  const inside = (file: BackupFile) => (path ? `${path}/${file.name}` : file.name);
  const tooLarge = list.files.some((file) => file.sizeBytes > largestDownload);
  return (
    <Section title={path || "Volumes, dumps and manifest"}>
      {status}
      <Rows
        label="Files"
        rows={list.files}
        id={(file) => file.name}
        empty="This directory is empty."
        columns={[
          { title: "Name", cell: (file) => (file.kind === BackupFileKind.DIRECTORY ? <Link to={directoryLink(inside(file))}>{file.name}/</Link> : file.name) },
          { title: "Size", cell: (file) => (file.kind === BackupFileKind.FILE ? (file.sizeBytes ? bytes(file.sizeBytes) : "Empty") : "-") },
          { title: "Changed", cell: (file) => localTime(file.modifiedAt) },
          {
            title: "Actions",
            cell: (file) =>
              file.kind === BackupFileKind.FILE &&
              (file.sizeBytes > largestDownload ? (
                "Too large"
              ) : (
                <Button size="md" kind="ghost" disabled={running} aria-label={`Download ${file.name}`} onClick={() => run(`Download ${file.name}`, () => download(stack, id, inside(file), file.name))}>
                  Download
                </Button>
              )),
          },
        ]}
      />
      {list.truncated && <Notice kind="info" title="The directory has more files" text={`These are the first ${list.files.length.toLocaleString()}. \`fk backup download\` gets any file by its path.`} />}
      {tooLarge && (
        <>
          <p>A file above 1 GiB is too large for the browser. Download it in a terminal:</p>
          <Command text={`fk backup download ${stack} PATH --backup ${id}`} />
        </>
      )}
    </Section>
  );
}

async function download(stack: string, backupId: string, path: string, name: string) {
  const parts: Uint8Array<ArrayBuffer>[] = [];
  for await (const { data } of backups.downloadBackupFile({ stack, backupId, path })) parts.push(data as Uint8Array<ArrayBuffer>);
  const url = URL.createObjectURL(new Blob(parts));
  const link = Object.assign(document.createElement("a"), { href: url, download: name });
  link.click();
  // The browser needs the address until it has started to save.
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}
