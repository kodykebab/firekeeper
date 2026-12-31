import {
  Content,
  Header,
  HeaderContainer,
  HeaderMenuButton,
  HeaderName,
  SideNav,
  SideNavItems,
  SideNavLink,
  SkipToContent,
  Theme,
} from "@carbon/react";
import { Renew, Reset, Activity, ChartNetwork, ChartLine, DataBase, Catalog, Dashboard, DataBackup, Layers, Settings, VirtualMachine } from "@carbon/icons-react";
import { lazy, Suspense, useSyncExternalStore } from "react";
import { Link, Route, Routes, useLocation } from "react-router";

import { bonfire } from "./appearance";
import { ActivityScreen } from "./screens/activity";
import { UpdatesScreen } from "./screens/updates";
import { AppsScreen } from "./screens/apps";
import { RecoveryScreen } from "./screens/recovery";
import { BackupsScreen } from "./screens/backups";
import { DiscoveredScreen } from "./screens/discovered";
import { TopologyScreen } from "./screens/topology";
import { StorageScreen } from "./screens/storage";
import { ResourcesScreen } from "./screens/resources";
import { IdleScreen } from "./screens/idle";
import { NodeScreen } from "./screens/node";
import { NodesScreen } from "./screens/nodes";
import { NewAppScreen } from "./screens/newapp";
import { OverviewScreen } from "./screens/overview";
import { SettingsScreen } from "./screens/settings";
import { BackupFilesScreen } from "./screens/backupfiles";
import { StackBackupsScreen } from "./screens/stackbackups";
import { StackScreen } from "./screens/stack";
import { StacksScreen } from "./screens/stacks";
import { WorkloadScreen } from "./screens/workload";
import { Gate } from "./gate";
import { Notice } from "./live";
import { Screen } from "./parts";

// The editor is large, so only its screen loads it.
const ApplyScreen = lazy(() => import("./screens/apply"));
const Tweaks = import.meta.env.DEV ? lazy(() => import("./tweaks")) : null;

const links = [
  { to: "/", title: "Overview", icon: Dashboard },
  { to: "/nodes", title: "Nodes", icon: VirtualMachine, parts: ["/discovered"] },
  { to: "/stacks", title: "Stacks", icon: Layers, parts: ["/workloads", "/apply", "/new", "/idle"] },
  { to: "/apps", title: "Apps", icon: Catalog },
  { to: "/updates",title:"Updates",icon:Renew },
  { to: "/topology", title: "Topology", icon: ChartNetwork },
  { to: "/resources", title: "Resources", icon: ChartLine },
  { to: "/storage", title: "Storage", icon: DataBase },
  { to: "/recovery", title: "Recovery", icon: Reset },
  { to: "/backups", title: "Backups", icon: DataBackup },
  { to: "/activity", title: "Activity", icon: Activity },
  { to: "/settings", title: "Settings", icon: Settings },
];

export function App() {
  const dark = useDarkTheme();
  return (
    <Theme theme={bonfire || dark ? "g100" : "white"} className="theme">
      <Gate>
        <HeaderContainer
          render={({ isSideNavExpanded, onClickSideNavExpand }) => (
            <>
              <Header aria-label="Firekeeper">
                <SkipToContent />
                <HeaderMenuButton
                  aria-label={isSideNavExpanded ? "Close menu" : "Open menu"}
                  onClick={onClickSideNavExpand}
                  isActive={isSideNavExpanded}
                />
                <HeaderName as={Link} to="/" prefix="">
                  Firekeeper
                </HeaderName>
              </Header>
              <Navigation open={isSideNavExpanded} close={() => isSideNavExpanded && onClickSideNavExpand()} />
            </>
          )}
        />
        <Content id="main-content">
          <Suspense fallback={null}>
            <Routes>
              <Route index element={<OverviewScreen />} />
              <Route path="nodes" element={<NodesScreen />} />
              <Route path="nodes/:name" element={<NodeScreen />} />
              <Route path="stacks" element={<StacksScreen />} />
              <Route path="stacks/:name" element={<StackScreen />} />
              <Route path="apps" element={<AppsScreen />} />
              <Route path="updates" element={<UpdatesScreen />} />
              <Route path="apply" element={<ApplyScreen />} />
              <Route path="new" element={<NewAppScreen />} />
              <Route path="workloads/:id" element={<WorkloadScreen />} />
              <Route path="recovery" element={<RecoveryScreen />} />
              <Route path="backups" element={<BackupsScreen />} />
              <Route path="backups/:name" element={<StackBackupsScreen />} />
              <Route path="backups/:name/:id" element={<BackupFilesScreen />} />
              <Route path="topology" element={<TopologyScreen />} />
              <Route path="storage" element={<StorageScreen />} />
              <Route path="resources" element={<ResourcesScreen />} />
              <Route path="idle" element={<IdleScreen />} />
              <Route path="discovered" element={<DiscoveredScreen />} />
              <Route path="activity" element={<ActivityScreen />} />
              <Route path="settings" element={<SettingsScreen />} />
              <Route path="*" element={<NotFound />} />
            </Routes>
          </Suspense>
        </Content>
      </Gate>
      {Tweaks && (
        <Suspense fallback={null}>
          <Tweaks />
        </Suspense>
      )}
    </Theme>
  );
}

function Navigation({ open, close }: { open: boolean; close: () => void }) {
  const { pathname } = useLocation();
  return (
    <SideNav aria-label="Main" expanded={open} onOverlayClick={close} onSideNavBlur={close}>
      <SideNavItems>
        {links.map(({ to, title, icon, parts = [] }) => {
          const active = to === "/" ? pathname === "/" : [to, ...parts].some((start) => pathname.startsWith(start));
          return (
            <SideNavLink key={to} as={Link} to={to} renderIcon={icon} isActive={active} aria-current={active ? "page" : undefined} onClick={close}>
              {title}
            </SideNavLink>
          );
        })}
      </SideNavItems>
    </SideNav>
  );
}

function NotFound() {
  return (
    <Screen title="No such page">
      <Notice kind="info" title="This address leads nowhere" text="Use the menu to find the screen." />
    </Screen>
  );
}

const darkQuery = matchMedia("(prefers-color-scheme: dark)");

function useDarkTheme(): boolean {
  return useSyncExternalStore(
    (changed) => {
      darkQuery.addEventListener("change", changed);
      return () => darkQuery.removeEventListener("change", changed);
    },
    () => darkQuery.matches,
  );
}
