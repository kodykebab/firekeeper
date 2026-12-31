import { Content, Header, HeaderContainer, HeaderMenuButton, HeaderName, SideNav, SideNavItems, SideNavLink, SkipToContent, Theme } from "@carbon/react";
import {
  Search,
  Help,
  Renew,
  Reset,
  Activity,
  ChartNetwork,
  ChartLine,
  DataBase,
  Catalog,
  Dashboard,
  DataBackup,
  Layers,
  Settings,
  VirtualMachine,
} from "@carbon/icons-react";
import { OperationFeed, OperationLinks, NotificationsScreen } from "./operations";
import { Palette } from "./palette";
import { Fragment, useRef, useState, useEffect, lazy, Suspense, useSyncExternalStore } from "react";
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

const sections = [
  {
    name: "Cluster",
    links: [
      { to: "/", title: "Overview", icon: Dashboard, guide: "quick-start" },
      { to: "/topology", title: "Topology", icon: ChartNetwork, guide: "topology" },
      { to: "/nodes", title: "Nodes", icon: VirtualMachine, parts: ["/discovered"], guide: "maintenance" },
      { to: "/resources", title: "Resources", icon: ChartLine, guide: "resources" },
    ],
  },
  {
    name: "Applications",
    links: [
      { to: "/stacks", title: "Stacks", icon: Layers, parts: ["/workloads", "/apply", "/new", "/idle"], guide: "manifest" },
      { to: "/apps", title: "Apps", icon: Catalog, guide: "apps" },
      { to: "/updates", title: "Updates", icon: Renew, guide: "apps" },
    ],
  },
  {
    name: "Data",
    links: [
      { to: "/storage", title: "Storage", icon: DataBase, guide: "storage" },
      { to: "/backups", title: "Backups", icon: DataBackup, guide: "backup" },
      { to: "/recovery", title: "Recovery", icon: Reset, guide: "backup" },
    ],
  },
  {
    name: "System",
    links: [
      { to: "/activity", title: "Activity", icon: Activity, parts: ["/notifications"], guide: "troubleshooting" },
      { to: "/settings", title: "Settings", icon: Settings, guide: "security" },
    ],
  },
];
const pages = sections.flatMap((section) => section.links.map((link) => ({ ...link, group: section.name })));
function activePage(path: string) {
  return pages.find((page) => path === page.to || path.startsWith(page.to + "/") || ("parts" in page && page.parts?.some((part) => path.startsWith(part))));
}

function Shell() {
  const { pathname } = useLocation();
  const [open, setOpen] = useState(false);
  const search = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.altKey || e.shiftKey || !(e.metaKey || e.ctrlKey) || e.key.toLowerCase() !== "k") return;
      if (document.querySelector('[role="dialog"]') || (e.target instanceof Element && e.target.closest("textarea,input,[contenteditable=true],.xterm")))
        return;
      e.preventDefault();
      setOpen(true);
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, []);
  return (
    <>
      <HeaderContainer
        render={({ isSideNavExpanded, onClickSideNavExpand }) => (
          <>
            <Header aria-label="Firekeeper">
              <SkipToContent />
              <HeaderMenuButton aria-label={isSideNavExpanded ? "Close menu" : "Open menu"} onClick={onClickSideNavExpand} isActive={isSideNavExpanded} />
              <HeaderName as={Link} to="/" prefix="">
                Firekeeper
              </HeaderName>
              <div className="tools">
                <OperationLinks />
                <button
                  ref={search}
                  type="button"
                  aria-label="Search Firekeeper Ctrl / ⌘ K"
                  aria-keyshortcuts="Control+K Meta+K"
                  title="Search Firekeeper"
                  onClick={() => {
                    if (isSideNavExpanded) onClickSideNavExpand();
                    setOpen(true);
                  }}
                >
                  <Search size={20} />
                  <kbd>Ctrl / ⌘ K</kbd>
                </button>
                <a
                  aria-label="Open guide for this page"
                  title="Open guide for this page"
                  rel="noreferrer"
                  target="_blank"
                  href={"https://kodykebab.xyz/firekeeper/guide/" + (activePage(pathname)?.guide ?? "features") + ".html"}
                >
                  <Help size={20} />
                </a>
              </div>
            </Header>
            <Navigation open={isSideNavExpanded} close={() => isSideNavExpanded && onClickSideNavExpand()} />
          </>
        )}
      />
      {open && (
        <Palette
          pages={pages}
          close={(restoreFocus) => {
            setOpen(false);
            if (restoreFocus) requestAnimationFrame(() => search.current?.focus());
          }}
        />
      )}
    </>
  );
}

export function App() {
  const dark = useDarkTheme();
  return (
    <Theme theme={bonfire || dark ? "g100" : "white"} className="theme">
      <Gate>
        <OperationFeed>
          <Shell />
          <Content id="main-content">
            <Suspense fallback={<p role="status">Loading editor…</p>}>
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
                <Route path="notifications" element={<NotificationsScreen />} />
                <Route path="activity" element={<ActivityScreen />} />
                <Route path="settings" element={<SettingsScreen />} />
                <Route path="*" element={<NotFound />} />
              </Routes>
            </Suspense>
          </Content>
        </OperationFeed>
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
        {pages.map(({ to, title, icon, group }, index) => {
          const active = activePage(pathname)?.to === to;
          return (
            <Fragment key={to}>
              {pages[index - 1]?.group !== group && <li className="navigation-group">{group}</li>}
              <SideNavLink as={Link} to={to} renderIcon={icon} isActive={active} aria-current={active ? "page" : undefined} onClick={close}>
                {title}
              </SideNavLink>
            </Fragment>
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
