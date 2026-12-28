import { Link } from "react-router";

import type { StackBackups } from "../gen/firekeeper/v1/backup_pb";
import { backups, deadline, ifAllowed, nodes } from "../api";
import { BackupTargets } from "../backuptargets";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { BackupState } from "../status";
import { bytes, localTime } from "../words";

const load = async () => {
  const [stackList, targetList, nodeList] = await Promise.all([
    backups.listBackups({}, deadline()),
    ifAllowed(backups.listBackupTargets({}, deadline())),
    nodes.list({}, deadline()),
  ]);
  return { stacks: stackList.stacks, targets: targetList?.targets, nodes: nodeList.nodes };
};

export const backupsPath = (stack: string) => `/backups/${encodeURIComponent(stack)}`;

const holdsData = (stack: StackBackups) => stack.volumes.length > 0 || stack.target !== "" || stack.backups.length > 0;

export function BackupsScreen() {
  const live = useLive(load);
  return (
    <Screen title="Backups" live={live}>
      <Loaded live={live}>
        {(data) => (
          <>
            <Section title="Stacks">
              <Rows
                label="Stacks"
                rows={data.stacks.filter(holdsData)}
                id={(stack) => stack.stack}
                empty="No stack keeps data in a volume."
                columns={[
                  { title: "Name", cell: (stack) => <Link to={backupsPath(stack.stack)}>{stack.stack}</Link> },
                  { title: "State", cell: (stack) => <BackupState stack={stack} /> },
                  { title: "Last backup", cell: (stack) => localTime(stack.backups[0]?.at) },
                  { title: "Size", cell: (stack) => (stack.backups[0] ? bytes(stack.backups[0].sizeBytes) : "-") },
                  { title: "Target", cell: (stack) => stack.target || "-" },
                ]}
              />
            </Section>
            {data.targets && <BackupTargets targets={data.targets} nodes={data.nodes} refresh={live.refresh} />}
          </>
        )}
      </Loaded>
    </Screen>
  );
}
