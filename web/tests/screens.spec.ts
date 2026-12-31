import { expect, test } from "@playwright/test";

import { CatalogService } from "../src/gen/firekeeper/v1/catalog_pb"
import { MetricsService, NodeService } from "../src/gen/firekeeper/v1/node_pb";
import { MoveState, StackService } from "../src/gen/firekeeper/v1/stack_pb";
import { clusterIn, type Condition } from "./controller";
import { expectUsable } from "./usable";

/** What each screen must say, by the condition of the cluster. */
const screens: { path: string; title: string; says: Record<Condition, string[]> }[] = [
  {
    path: "/", title: "Overview",
    says: { fresh: ["Nothing needs you","Most memory available", "5.0 GiB", "Review protection", "arch", "is full in about 12 days", "container.memory: 160Mi", "Newest deployments"], stale: ["1 thing needs you", "Unreachable", "heard 47 min ago", "Check its power and its network"], blocked: ["6 things need you", "Crash loop", "Read the logs", "Another machine used the key", "Choose which version to keep", "The image keeps data in /data", "Waits for approval", "Backups of notes"], empty: ["First deployment","Quick start guide","Nothing runs yet", "No nodes yet", "No stacks yet"] },
  },
  { path: "/nodes", title: "Nodes", says: { fresh: ["Online"], stale: ["Unreachable"], blocked: ["Online, not ready", "Waits for approval"], empty: ["No nodes yet"] } },
  {
    path: "/nodes/arch", title: "arch",
    says: { fresh: ["At most 90 min and 16.0 GiB"], stale: ["Unreachable", "was running 47 min ago"], blocked: ["Choose what to keep", "notes-db-password"], empty: ["arch does not exist"] },
  },
  { path: "/nodes/arch?tab=metrics", title: "arch", says: { fresh: ["Awake and asleep", "Memory used"], stale: ["Unreachable", "Memory used"], blocked: ["Choose what to keep", "Memory used"], empty: ["arch does not exist"] } },
  { path: "/stacks", title: "Stacks", says: { fresh: ["Running", "4 running, 1 ready, 1 asleep"], stale: ["Unknown"], blocked: ["Blocked"], empty: ["No stacks yet"] } },
  { path: "/stacks/notes", title: "notes", says: { fresh: ["Running", "Asleep", "nas.example.ts.net", "/srv/firekeeper/notes-db", "/srv/old/notes-db on attic"], stale: ["was running 47 min ago", "Moving from attic to arch"], blocked: ["Crash loop", "The move to attic failed"], empty: ["This stack has no workloads"] } },
  {
    path: "/workloads/w-web", title: "notes/web",
    says: { fresh: ["Running", "notes.local", "nas.example.ts.net", "fk forward notes/web 8080"], stale: ["Unknown", "was running 47 min ago"], blocked: ["The container ended 5 times", "then choose Retry", "password authentication failed", "The image keeps data in /data"], empty: ["w-web does not exist"] },
  },
  { path: "/workloads/w-web?tab=summary", title: "notes/web", says: { fresh: ["notes.local"], stale: ["was running 47 min ago"], blocked: ["The container ended 5 times", "sudo firekeeper-agent-setup public 443"], empty: ["w-web does not exist"] } },
  { path: "/workloads/w-web?tab=metrics", title: "notes/web", says: { fresh: ["Memory used"], stale: ["Memory used"], blocked: ["The container ended 5 times", "Memory used"], empty: ["w-web does not exist"] } },
  { path: "/workloads/w-web?tab=configuration", title: "notes/web", says: { fresh: ["Generation"], stale: ["Generation"], blocked: ["CRASH_LOOP", "The container ended 5 times"], empty: ["w-web does not exist"] } },
  {
    path: "/workloads/w-web?tab=variables", title: "notes/web",
    says: { fresh: ["LOG_LEVEL", "notes-db-password", "also in notes/db", "Add variable"], stale: ["LOG_LEVEL"], blocked: ["a preview gets its variables from the stack notes"], empty: ["w-web does not exist"] },
  },
  {
    path: "/workloads/w-shop?tab=deployments", title: "notes/shop",
    says: { fresh: ["9f2c41d07be3", "Current version", "Roll back", "fk deploy notes/shop"], stale: ["was running 47 min ago"], blocked: ["This app has no version yet", "Not deployed"], empty: ["w-shop does not exist"] },
  },
  { path: "/workloads/w-cleanup", title: "notes/cleanup", says: { fresh: ["Ready", "next run", "30 3 * * *"], stale: ["Unknown"], blocked: ["Failed", "it ran longer than 1h"], empty: ["w-cleanup does not exist"] } },
  { path: "/workloads/w-cleanup?tab=summary", title: "notes/cleanup", says: { fresh: ["Ready"], stale: ["Unknown"], blocked: ["it ran longer than 1h", "Missed run"], empty: ["w-cleanup does not exist"] } },
  { path: "/workloads/w-reports?tab=summary", title: "notes/reports", says: { fresh: ["Asleep", "/reports/daily", "complete", "None yet"], stale: ["/cache/refresh"], blocked: ["it answered with status 500", "Missed call"], empty: ["w-reports does not exist"] } },
  { path: "/apps", title: "Apps", says: { fresh: ["Memos", "PostgreSQL", "512 MiB", "25.2.0 to 26.11.3", "friends, not checked"], stale: ["Memos"], blocked: ["The old version and its data are back", "answered with the status 404"], empty: ["The catalog is empty", "Nobody checks their apps"] } },
  { path: "/resources?tab=suggestions",title:"Resources",says:{fresh:["container.memory: 160Mi"],stale:["container.memory: 160Mi"],blocked:["container.memory: 160Mi"],empty:["No current suggestions"]}},
  { path: "/resources?tab=power",title:"Resources",says:{fresh:["14.0 h","2 host resumes","Review consolidation"],stale:["Unavailable"],blocked:["A backup runs"],empty:["No hosts available for power planning"]}},
  { path:"/topology",title:"Topology",says:{fresh:["Node actions","6 connections"],stale:["unreachable"],blocked:["Low memory"],empty:["No visible items"]}},
  { path: "/storage", title:"Storage", says:{fresh:["solid-state","cache","fast","About 12 days","24.0 GiB","Latest backup checked","Previous host after move"],stale:["No current inventory"],blocked:["read-only","No forecast","Backup shares this filesystem"],empty:["No visible nodes"]}},
  { path: "/resources", title: "Resources", says: { fresh: ["14%","P95 84 MiB"], stale:["Offline"], blocked:["Unknown"], empty:["No visible nodes"] } },
  { path: "/idle", title: "Idle", says: { fresh: ["notes/reports", "82% · 137.8 h", "38 ms", "2.1 s"], stale: ["Unknown", "82% · 137.8 h"], blocked: ["notes/reports", "82% · 137.8 h"], empty: ["No workload sleeps"] } },
  { path: "/recovery", title:"Recovery", says:{fresh:["Snapshot within 24 hours","Latest point checked","7 daily","Run drill"],stale:["Operation pending"],blocked:["Drill failed"],empty:["Set up a backup target"]}},
  { path: "/backups", title: "Backups", says: { fresh: ["Protected", "Not protected", "812 MiB", "/mnt/usb/backups on arch"], stale: ["Backup in progress"], blocked: ["Failed"], empty: ["No stack keeps data", "No target yet"] } },
  {
    path: "/backups/notes", title: "Backups of notes",
    says: { fresh: ["Protected", "1,204", "Backup on arch, complete since", "the apps started from the backup"], stale: ["Backup on arch, not complete yet"], blocked: ["connection refused", "The apps did not start from the newest backup", "The volumes still hold the old data"], empty: ["The stack notes does not exist"] },
  },
  { path: "/discovered", title: "Discovered", says: { fresh: ["immich", "Stop observing"], stale: ["was running 9 min ago"], blocked: ["Observe", "podman (alex) on arch did not answer"], empty: ["Nothing found"] } },
  { path: "/activity", title: "Activity", says: { fresh: ["restart requested"], stale: ["Node offline"], blocked: ["Crash loop"], empty: ["No jobs match", "No events match"] } },
  { path: "/settings", title: "Settings", says: { fresh: ["laptop (this device)", "Viewer on stack notes", "Ntfy at ntfy.sh", "firekeeper.example.ts.net", "The tunnel is online", "In Cloudflare", "Shells are on", "fk prometheus DIRECTORY", "fk upgrade"], stale: ["None", "The certificate failed", "Cloudflare does not answer"], blocked: ["Waits for approval", "ntfy.sh refused the message", "Sign in to Tailscale", "The tunnel is offline", "A record with that host already exists"], empty: ["No secrets", "Nobody hears about a failure", "Shells are off", "fk tailnet connect", "in your own domain"] } },
];

for (const { path, title, says } of screens) {
  for (const condition of ["fresh", "stale", "blocked", "empty"] as const) {
    test(`${path} with ${condition} data`, async ({ page }, information) => {
      await clusterIn(condition).attach(page);
      await page.goto(path);
      const main = page.getByRole("main");
      for (const text of says[condition]) await expect(main.getByText(text).first()).toBeVisible();
      if (path === "/" && condition === "empty") {
        await expect(main.getByRole("link", { name: "Quick start guide" })).toHaveAttribute("href", /guide\/quick-start\.html$/);
      }
      if (!text404(says[condition])) {
        await expect(page.getByRole("heading", { level: 1 })).toHaveText(title);
        await expect(main.getByText(/^Updated /)).toBeVisible();
      }
      await expectUsable(page);
      if (process.env.SCREENSHOTS) await page.screenshot({ path: `${process.env.SCREENSHOTS}/${information.project.name}${path.replaceAll(/[/?=]/g, "_")}-${condition}.png`, fullPage: true });
    });
  }
}

test("topology follows connections and keeps focus across views",async({page})=>{
 await clusterIn("fresh").attach(page)
 await page.goto("/topology")
 await page.getByRole("button",{name:"Next",exact:true}).click()
 await expect(page.getByRole("button",{name:/hosts files stack/})).toBeVisible()
 await page.getByRole("button",{name:"Previous",exact:true}).click()
 await page.getByRole("button",{name:/hosts notes stack/}).click()
 await page.getByRole("button",{name:/contains notes\/web container/}).click()
 await page.getByLabel("Map view").selectOption("health")
 await expect(page.getByRole("link",{name:"Read logs"})).toHaveAttribute("href","/workloads/w-web?tab=logs")
 await page.getByLabel("Find an item").fill("arch")
 await page.getByRole("button",{name:"host · arch"}).click()
 await expect(page.getByText("CPU 21%",{exact:false})).toBeVisible()
 await expectUsable(page)
})

test("drain preview sends overrides and explains blockers",async({page})=>{
 await clusterIn("fresh").on(MetricsService.method.planDrain,r=>({plan:{strategy:"drain",steps:[{stack:"notes",from:r.node,to:r.destinations.notes}]},blockers:["The router needs this host."]})).attach(page)
 await page.goto("/nodes/arch?tab=maintenance")
 await page.getByLabel("Destination for notes").fill("spare")
 await page.getByText("Preview evacuation").click()
 await expect(page.getByText("1. notes from arch to spare")).toBeVisible()
 await expect(page.getByText(/Blocked: The router/)).toBeVisible()
 await expect(page.getByRole("button",{name:"Evacuate node"})).toHaveCount(0)
 await expectUsable(page)
 await page.getByLabel("Destination for notes").clear()
 await expect(page.getByText("1. notes from arch to spare")).toHaveCount(0)
})

for(const failure of [false,true]){
test("drain holds the node only after verified moves, failure="+failure,async({page})=>{
 const finished:string[]=[]
 await clusterIn("fresh").on(MetricsService.method.planDrain,()=>({nodeId:"source",plan:{strategy:"drain",steps:[{stack:"notes",from:"arch",to:"spare",revision:2n}]}}))
 .on(MetricsService.method.startRebalanceStep,()=>({}))
 .on(StackService.method.get,()=>({stack:{name:"notes",node:"spare",revision:4n,move:{from:"arch",to:"spare",state:failure?MoveState.FAILED:MoveState.SUCCEEDED,error:failure?"Backup failed":""}}}))
 .on(NodeService.method.finishDrain,r=>{finished.push(r.nodeId+"/"+r.completed[0].stack);return {}}).attach(page)
 await page.goto("/nodes/arch?tab=maintenance")
 await page.getByText("Preview evacuation").click()
 await page.getByRole("button",{name:"Evacuate node"}).click()
 await page.getByRole("button",{name:"Start evacuation"}).click()
 await expect(page.getByText(failure?/Stopped at notes/:/Maintenance hold confirmed/)).toBeVisible()
 expect(finished).toEqual(failure?[]:["source/notes"])
 await expectUsable(page)
})
}

test("catalog filters and previews without installing",async({page})=>{
 await clusterIn("fresh").on(CatalogService.method.draft,r=>({manifest:"name: "+r.stack+"\nnode: arch"})).attach(page)
 await page.goto("/apps")
 await page.getByLabel("Find an app").fill("notes")
 await page.getByLabel("Category",{exact:true}).selectOption("Reading")
 await page.getByLabel("Storage",{exact:true}).selectOption("managed")
 await page.getByLabel("Memory limit (MiB)",{exact:true}).selectOption("128")
 await expect(page.getByText(/No matches/)).toBeVisible()
 await page.getByLabel("Memory limit (MiB)",{exact:true}).selectOption("256")
 await expect(page.getByText("1 of 3 apps")).toBeVisible()
 await page.getByText("Requirements for Memos").click()
 await expect(page.getByText("memos-data")).toBeVisible()
 await expectUsable(page)
 await page.getByRole("button",{name:"Install Memos"}).click()
 const dialog=page.getByRole("dialog")
 await dialog.getByText("Preview manifest").click()
 await expect(dialog.getByText(/name: memos/)).toBeVisible()
 await dialog.getByLabel("Stack",{exact:true}).fill("elsewhere")
 await expect(dialog.getByText(/name: memos/)).toHaveCount(0)
 await dialog.getByText("Cancel").click()
 await page.getByText("Clear filters").click()
 await expect(page.getByText("3 of 3 apps")).toBeVisible()
})
test("registry checks review the installed image and show an immutable result",async({page})=>{
 let checked=false
 const current="docker.io/library/web:1.0"
 await clusterIn("fresh")
 .on(CatalogService.method.listUpdates,()=>({images:[{workload:"web",stack:"shop",architecture:"arm64",current,canCheck:true,candidate:checked?"docker.io/library/web:2.0@sha256:"+"a".repeat(64):"",major:checked}]}))
 .on(CatalogService.method.checkImage,r=>{checked=r.stack==="shop"&&r.workload==="web"&&r.current===current;return {}})
 .attach(page)
 await page.goto("/updates")
 await page.getByRole("button",{name:"Check shop/web"}).click()
 await expect(page.getByText(/Major version/)).toBeVisible()
 await page.getByText("Image digest").click()
 await expect(page.getByText(/sha256/)).toBeVisible()
 await expectUsable(page)
})
test("image update sends the reviewed pin and stack revision",async({page})=>{
 let pin=""
 const image="docker.io/library/web:2.0@sha256:"+"a".repeat(64)
 await clusterIn("fresh").on(CatalogService.method.listUpdates,()=>({updates:[{stack:"shop",app:"@web",title:"web",from:"1.8",to:"2.0",revision:3n,major:true,images:{web:image},stateless:true,state:1}]})).on(CatalogService.method.startUpdate,r=>{if(r.revision===3n&&r.acceptMajor)pin=r.images.web;return {}}).attach(page)
 await page.goto("/updates")
 await page.getByRole("button",{name:"Update",exact:true}).click()
 const dialog=page.getByRole("dialog")
 await expect(dialog.getByText(image)).toBeVisible()
 await expectUsable(page)
 await dialog.getByRole("button",{name:"Update",exact:true}).click()
 await expect(dialog).toHaveCount(0)
 expect(pin).toBe(image)
})

test("schedule and cancel a reviewed update",async({page})=>{
 let scheduled=false
 await clusterIn("fresh").on(CatalogService.method.listUpdates,()=>({updates:[{stack:"shop",app:"@web",title:"web",revision:3n,images:{web:"web:1.5"},stateless:true,state:scheduled?7:1,scheduleId:scheduled?"pending":""}]})).on(CatalogService.method.startUpdate,r=>{scheduled=Boolean(r.starts&&r.ends&&r.starts.seconds<r.ends.seconds);return {}}).on(CatalogService.method.cancelUpdate,r=>{if(r.scheduleId==="pending")scheduled=false;return {}}).attach(page)
 await page.goto("/updates")
 const dialog=page.getByRole("dialog")
 await page.getByRole("button",{name:"Update",exact:true}).click()
 await dialog.getByText("Schedule a maintenance window").click()
 await dialog.getByLabel("Start in local time").fill("2099-01-01T11:00")
 await dialog.getByLabel("End in local time").fill("2099-01-01T12:00")
 await expectUsable(page)
 await dialog.getByRole("button",{name:"Schedule update"}).click()
 await page.getByRole("button",{name:"Cancel schedule"}).click()
 await dialog.getByRole("button",{name:"Cancel update"}).click()
 await expect(page.getByRole("button",{name:"Update",exact:true})).toBeVisible()
 expect(scheduled).toBe(false)
})
test("batch review leaves major releases for individual approval",async({page})=>{
 const list=["one","two","three"].map((stack,i)=>({stack,title:"web",app:"@web",images:{web:"web:1.5"},stateless:true,revision:1n,state:1,to:"1.5",major:i===2}))
 const approved:string[]=[]
 await clusterIn("fresh").on(CatalogService.method.listUpdates,()=>({updates:list})).on(CatalogService.method.startUpdate,r=>{approved.push(r.stack);return {}}).attach(page)
 await page.goto("/updates")
 await page.getByText("one / web to 1.5").click()
 await page.getByText("two / web to 1.5").click()
 await expect(page.getByText("three / web to 1.5")).toHaveCount(0)
 await page.getByRole("button",{name:"Review selected"}).click()
 await expectUsable(page)
 await page.getByRole("button",{name:"Approve selected"}).click()
 await expect(page.getByText(/2 approvals accepted/)).toBeVisible()
 expect(approved).toEqual(["one","two"])
})
const text404 = (texts: string[]) => texts.some((text) => text.endsWith("does not exist"));

for (const failed of [false, true]) {
  test(`rebalance starts the next move only after success (failure=${failed})`, async ({ page }) => {
    const started: string[] = [];
    const steps = ["notes", "books"].map((stack) => ({ stack, from: "a", to: "b", revision: 1n, benefit: "Reduce pressure" }));
    await clusterIn("fresh")
      .on(MetricsService.method.planRebalance, () => ({ strategy: "spread", steps }))
      .on(MetricsService.method.startRebalanceStep, (r) => {
        started.push(r.step!.stack);
        return {};
      })
      .on(StackService.method.get, ({ name }) => ({
        stack: {
          name,
          node: "b",
          revision: 3n,
          move: { from: "a", to: "b", state: failed ? MoveState.FAILED : MoveState.SUCCEEDED, error: failed ? "Backup failed" : "" },
        },
      }))
      .attach(page);
    await page.goto("/resources?tab=rebalance");
    await page.getByRole("button", { name: "Preview moves" }).click();
    await page.getByRole("button", { name: "Apply moves" }).click();
    expect(started).toEqual([]);
    await page.getByRole("dialog").getByRole("button", { name: "Start moves" }).click();
    await expect(page.getByText(failed ? /Stopped at notes.*Completed 0 of 2/ : /Moves complete/)).toBeVisible();
    expect(started).toEqual(failed ? ["notes"] : ["notes", "books"]);
  });
}

for (const stale of [false, true]) {
  test(`suggestion review checks the draft revision (stale=${stale})`, async ({ page }) => {
    const applied: string[] = [];
    await clusterIn("fresh")
      .on(MetricsService.method.reviewInsight, () => ({
        manifest: "reviewed",
        reason: "Low usage",
        setting: "container.memory: 160Mi",
        revision: stale ? 2n : 3n,
      }))
      .on(StackService.method.apply, (r) => {
        applied.push(r.manifest);
        return { jobIds: ["job"] };
      })
      .attach(page);
    await page.goto("/resources?tab=suggestions");
    await page.getByRole("link", { name: "Review suggestion" }).click();
    if (stale) {
      await expect(page.getByText(/Stack changed/)).toBeVisible();
      await expect(page.getByRole("button", { name: "Apply suggestion" })).toHaveCount(0);
      expect(applied).toEqual([]);
      return;
    }
    await expect(page.getByText(/Low usage/)).toBeVisible();
    await page.getByRole("button", { name: "Apply suggestion" }).click();
    await expect(page.getByRole("link", { name: "Follow the jobs" })).toBeVisible();
    expect(applied).toEqual(["reviewed"]);
  });
}

test("rebalance preview resets when the strategy changes",async ({page})=>{
  await clusterIn("fresh").on(MetricsService.method.planRebalance,r=>({strategy:r.strategy,steps:[{stack:"notes",from:"studio",to:"base",benefit:"Reduce pressure",sourceBeforeBytes:1n<<30n,sourceAfterBytes:2n<<30n,destinationBeforeBytes:4n<<30n,destinationAfterBytes:3n<<30n,copyBytes:256n<<20n,warnings:["Port changes address"]}],skipped:["db: missing backup"]})).attach(page)
  await page.goto("/resources?tab=rebalance")
  await page.getByRole("button",{name:"Preview moves"}).click()
  await expect(page.getByText("1. notes from studio to base")).toBeVisible()
  await expect(page.getByText(/Estimated copy: 256 MiB/)).toBeVisible()
  await page.getByText("Skipped (1)").click()
  await expect(page.getByText("db: missing backup")).toBeVisible()
  await expectUsable(page)
  await page.getByLabel("Plan strategy").selectOption("spread")
  await expect(page.getByText("1. notes from studio to base")).toHaveCount(0)
})

test("placement strategy and labels are separate changes", async ({page})=>{
 const seen:string[]=[]
 await clusterIn("fresh").on(MetricsService.method.setPlacement,r=>{seen.push([r.strategy,r.node,r.label,r.value].join("/")); return {}}).attach(page)
 await page.goto("/resources?tab=placement")
 await page.getByLabel("Default strategy").selectOption("spread")
 await page.getByRole("button",{name:"Save strategy"}).click()
 await expect.poll(()=>seen.length).toBe(1)
 await page.locator("#label-node").selectOption("arch")
 await page.locator("#node-label").fill("storage=nvme")
 await page.getByRole("button",{name:"Save label"}).click()
 await expect.poll(()=>seen).toEqual(["spread///","/arch/storage/nvme"])
})

test("the apply screen", async ({ page }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/apply?stack=notes");
  await page.getByRole("button", { name: "Show plan" }).click();
  await expect(page.getByText("Update, needs a new container")).toBeVisible();
  await expect(page.getByText("Removes the variables SENTRY_DSN")).toBeVisible();
  await expect(page.getByText("Not in the manifest, stays as it is")).toBeVisible();
  await expectUsable(page);
});

test("a stack warns about the old copy on a lost node", async ({ page }) => {
  await clusterIn("fresh")
    .on(StackService.method.get, () => ({
      stack: { name: "web", node: "arch", revision: 4n, replaceOnUnreachable: true, workloads: [{ id: "w-web", stack: "web", name: "web", node: "arch", oldNodes: ["attic"] }] },
    }))
    .attach(page);
  await page.goto("/stacks/web");
  await expect(page.getByText("An old copy can still run on attic")).toBeVisible();
  await expect(page.getByText("Another node starts the stack after 5 minutes")).toBeVisible();
  await expectUsable(page);
});

test("the palette searches visible cluster objects and opens the right page",async({page})=>{
 await clusterIn("fresh").attach(page)
 await page.goto("/")
 await expect(page.getByRole("heading",{level:1})).toHaveText("Overview")
 await page.keyboard.press("Control+k")
 const input=page.getByRole("combobox",{name:"Find a page, node, stack or workload"})
 await expect(input).toBeFocused()
 await input.fill("notes/web")
 await expect(page.getByRole("option",{name:/notes\/web/})).toBeVisible()
 await expectUsable(page)
 await input.press("Enter")
 await expect(page).toHaveURL(/workloads\/w-web/)
 await page.getByRole("button",{name:"Search Firekeeper"}).click()
 await input.fill("xyz-absent")
 await expect(page.getByRole("status").filter({hasText:"No results"})).toBeVisible()
 await input.press("Escape")
 await expect(page.getByRole("button",{name:"Search Firekeeper"})).toBeFocused()
 await expect(page.getByRole("link",{name:"Open guide for this page"})).toHaveAttribute("href",/guide\/manifest\.html$/)
})

test("the menu on a phone covers the page and does not squeeze it", async ({ page, isMobile }) => {
  test.skip(!isMobile, "the menu is always open on a large screen");
  await clusterIn("fresh").attach(page);
  await page.goto("/");
  const table = page.getByRole("table", { name: "Nodes" });
  const width = (await table.boundingBox())!.width;
  await page.getByRole("button", { name: "Open menu" }).click();
  await expect(page.getByRole("button", { name: "Close menu" })).toBeVisible();
  expect((await table.boundingBox())!.width).toBe(width);
});

test("the menu shows that a workload belongs to the stacks", async ({ page, isMobile }) => {
  await clusterIn("fresh").attach(page);
  await page.goto("/workloads/w-web");
  if (isMobile) await page.getByRole("button", { name: "Open menu" }).click();
  await expect(page.getByRole("link", { name: "Stacks" })).toHaveAttribute("aria-current", "page");
});

for (const { from, link, title } of [
  { from: "Nodes", link: "Discovered workloads", title: "Discovered" },
  { from: "Stacks", link: "Idle workloads", title: "Idle" },
]) {
  test(`the page ${title} opens from ${from}, and the menu stays there`, async ({ page, isMobile }) => {
    await clusterIn("fresh").attach(page);
    await page.goto(`/${from.toLowerCase()}`);
    await page.getByRole("link", { name: link }).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(title);
    if (isMobile) await page.getByRole("button", { name: "Open menu" }).click();
    await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: from })).toHaveAttribute("aria-current", "page");
  });
}

test("power opens a consolidation preview without changing the default",async({page})=>{
  await clusterIn("fresh").attach(page)
  await page.goto("/resources")
  await page.getByRole("tab",{name:"Power"}).click()
  await expect(page.getByText(/extra sleep if cleared/)).toBeVisible()
  await page.getByRole("link",{name:"Preview consolidation"}).click()
  await expect(page.getByLabel("Plan strategy")).toHaveValue("consolidate")
  await page.getByRole("tab",{name:"Placement"}).click()
  await expect(page.getByLabel("Default strategy")).toHaveValue("balanced")
})
