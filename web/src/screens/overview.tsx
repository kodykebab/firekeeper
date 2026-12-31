import { PauseFilled, PlayFilled } from "@carbon/icons-react";
import { Button } from "@carbon/react";
import { useState } from "react";
import { Link } from "react-router";

import { bonfire } from "../appearance";
import { Connectivity, Summary } from "../gen/firekeeper/v1/common_pb";
import type { Insight } from "../gen/firekeeper/v1/node_pb";
import type { Deploy } from "../gen/firekeeper/v1/deploy_pb";
import { backups, clusterAdmin, deadline, deploys, metrics, nodes, stacks, ifAllowed } from "../api";
import book from "../art/book.webp";
import coiledSword from "../art/coiled-sword.webp";
import flask from "../art/flask.webp";
import shield from "../art/shield.webp";
import { Hud, Shortcut } from "../hud";
import { Loaded, useLive } from "../live";
import { Rows, Screen, Section } from "../parts";
import { Problems, problemsOf } from "../problems";
import { NodeState } from "../status";
import { bytes, localTime } from "../words";
import { DeploymentSource, DeploymentState } from "./deploys";
import { InviteNode } from "./nodes";
import { StackHealth } from "./stacks";
import { workloadPath } from "./workload";

/** The page of an app has all its deployments. */
const newest = 5;

const load = async () => {
  const [nodeList, stackList, backupList, insightList, deployList, admin] = await Promise.all([
    nodes.list({}, deadline()),
    stacks.list({}, deadline()),
    backups.listBackups({}, deadline()),
    metrics.listInsights({}, deadline()),
    deploys.list({}, deadline()),
    clusterAdmin(),
  ]);
  return { nodes: nodeList.nodes, stacks: stackList.stacks, backups: backupList.stacks, insights: insightList.insights, deploys: deployList.deploys, admin };
};

export function OverviewScreen() {
  const live = useLive(load);
  const online = live.data?.nodes.some((node) => node.approved && node.connectivity === Connectivity.ONLINE);
  const pending = live.data?.nodes.find((node) => !node.approved);
  const [paused, setPaused] = useState(false);
  return (
    <Screen
      title="Overview"
      live={live}
      scene={live.data?.nodes.length ? "shrine" : "shrine-dark"}
      action={
        <>
          {bonfire && (
            <Button
              className="shrine-motion"
              kind="ghost"
              size="md"
              hasIconOnly
              iconDescription={paused ? "Resume shrine motion" : "Pause shrine motion"}
              renderIcon={paused ? PlayFilled : PauseFilled}
              onClick={() => setPaused(!paused)}
            />
          )}
          {live.data?.admin && !live.error && (
            online ? <Button as={Link} to="/new" size="md">New app</Button>
            : pending ? <Button as={Link} to={`/nodes/${pending.name}`} size="md">Review node</Button>
            : live.data.nodes.length ? <Button as={Link} to="/nodes" size="md">Check nodes</Button>
            : <InviteNode />
          )}
        </>
      }
    >
      <Loaded live={live}>
        {(data) => {
          const workloads = data.stacks.flatMap((stack) => stack.workloads);
          const old = live.error !== undefined;
          const problems = problemsOf({ ...data, workloads, receivedAt: live.receivedAt }, old);
          return (
            <>
              <div className="hearth" data-paused={paused}>
                {bonfire && <Hud nodes={data.nodes.filter(({ approved }) => approved).map(({ name }) => name)} well={data.nodes.length > 0 && problems.length === 0 && !old} />}
                <Problems problems={problems} nodes={data.nodes} old={old} />
                {bonfire && (
                  <div className="belt">
                    <nav className="belt__slots" aria-label="Shortcuts">
                      <Shortcut to="/nodes" picture={coiledSword} title="Nodes">{data.nodes.length}</Shortcut>
                      <Shortcut to="/stacks" picture={shield} title="Stacks">{data.stacks.length}</Shortcut>
                      <Shortcut to="/apps" picture={book} title="Apps" />
                      <Shortcut to="/backups" picture={flask} title="Backups">{data.backups.reduce((sum, stack) => sum + stack.backups.length, 0)}</Shortcut>
                    </nav>
                    <p className="count">
                      Running <strong>{`${workloads.filter(({ summary }) => summary === Summary.RUNNING).length} / ${workloads.length}`}</strong>
                    </p>
                  </div>
                )}
              </div>
{data.nodes.length>0&&!old&&<Capacity recommendations={data.insights.length} unprotected={data.backups.filter(s=>s.node&&s.volumes.length&&(!s.target||!s.backups.some(b=>b.target===s.target))).length}/>}
{!data.stacks.length&&data.admin&&!old&&<div className="board"><Section title="First deployment">
<p>{online?"Choose a catalog app or review a manifest before deploying.":"Invite and approve a node, then check that it is online."}</p>
<div className="actions">{online&&<Link to="/apps">Explore the catalog</Link>}<Link to="/backups">Prepare backup storage</Link><a rel="noreferrer" target="_blank" href="https://kodykebab.xyz/firekeeper/guide/quick-start.html">Quick start guide</a></div></Section></div>}
              <div className="boards">
                <div className="board">
                  <Section title="Nodes">
                    <Rows
                      label="Nodes"
                      rows={data.nodes}
                      id={(node) => node.id}
                      empty={data.admin ? "No nodes yet. Invite a node to run your first app." : "No visible nodes. Ask a cluster admin for access."}
                      columns={[
                        { title: "Name", cell: (node) => <Link to={`/nodes/${node.name}`}>{node.name}</Link> },
                        { title: "State", cell: (node) => <NodeState node={node} receivedAt={live.receivedAt} /> },
                        { title: "Workloads", cell: (node) => workloads.filter((workload) => workload.node === node.name).length },
                      ]}
                    />
                  </Section>
                </div>
                <div className="board">
                  <Section title="Stacks">
                    <Rows
                      label="Stacks"
                      rows={data.stacks}
                      id={(stack) => stack.name}
                      empty={data.admin && online ? <>No stacks yet. <Link to="/new">Deploy an app.</Link></> : "No stacks yet."}
                      columns={[
                        { title: "Name", cell: (stack) => <Link to={`/stacks/${stack.name}`}>{stack.name}</Link> },
                        { title: "State", cell: (stack) => <StackHealth stack={stack} /> },
                        { title: "Node", cell: (stack) => stack.node },
                      ]}
                    />
                  </Section>
                </div>
              </div>
              {data.deploys.length > 0 && (
                <div className="board">
                  <Newest deploys={data.deploys.slice(0, newest)} />
                </div>
              )}
              {data.insights.length > 0 && (
                <div className="board">
                  <Suggestions insights={data.insights} admin={data.admin} />
                </div>
              )}
            </>
          );
        }}
      </Loaded>
    </Screen>
  );
}

function Newest({ deploys }: { deploys: Deploy[] }) {
  return (
    <Section title="Newest deployments">
      <Rows
        label="Newest deployments"
        rows={deploys}
        id={(deploy) => deploy.id}
        empty=""
        columns={[
          { title: "App", cell: (deploy) => <Link to={`${workloadPath({ id: deploy.workloadId })}?tab=deployments`}>{`${deploy.stack}/${deploy.workload}`}</Link> },
          { title: "State", cell: (deploy) => <DeploymentState deploy={deploy} /> },
          { title: "Source", cell: (deploy) => <DeploymentSource deploy={deploy} /> },
          { title: "Started", cell: (deploy) => localTime(deploy.at) },
        ]}
      />
    </Section>
  );
}

function Capacity({recommendations,unprotected}:{recommendations:number,unprotected:number}){
const live=useLive(()=>ifAllowed(metrics.listResources({},deadline())).then(r=>r?.nodes??[]))
const online=live.data?.filter(n=>n.online)??[]
const available=online.map(n=>n.availableBytes).filter((n):n is bigint=>n!==undefined)
const best=available.reduce<bigint|undefined>((max,v)=>max===undefined||v>max?v:max,undefined)
return <div className="board">
<section aria-label="Cluster priorities" className="priorities">
<Link to="/resources">
<strong>{live.error!==undefined?"Unavailable":!live.data?"Loading…":best===undefined?"Unknown":bytes(best)}</strong>
<span>Most memory available on one online host</span>
<small>{available.length} of {online.length} online hosts measured</small>
</Link>
<Link to="/resources?tab=overview"><strong>{recommendations}</strong><span>Suggestions to review</span><small>Check usage history</small></Link>
<Link to="/recovery"><strong>{unprotected}</strong><span>Stacks missing a policy or point</span><small>Review protection</small></Link>
</section>
</div>
}

export function Suggestions({ insights, admin }: { insights: Insight[]; admin: boolean }) {
  return (
    <Section title="Suggestions">
      <Rows
        label="Suggestions"
        rows={insights}
        id={(insight) => `${insight.node}-${insight.workloadId}-${insight.kind}-${insight.text}`}
        empty=""
        columns={[
          {
            title: "For",
            cell: ({ node, stack, workload, workloadId }) =>
              workloadId ? (
                <Link to={workloadPath({ id: workloadId })}>{`${stack}/${workload}`}</Link>
              ) : stack ? (
                <Link to={`/stacks/${stack}`}>{stack}</Link>
              ) : (
                <Link to={`/nodes/${node}`}>{node}</Link>
              ),
          },
          { title: "Why", cell: (insight) => insight.text },
          {
            title: "Change",
            cell: (insight) =>
              insight.change ? (
                <>
                  <code>{insight.change}</code>
                  {admin && insight.stack && (
                    <p>
                      {insight.workload ? (
                        <Link to={`/apply?stack=${insight.stack}&workload=${insight.workload}&suggestion=${insight.kind}`}>Review suggestion</Link>
                      ) : (
                        <Link to={`/resources?stack=${insight.stack}`}>Compare hosts</Link>
                      )}
                    </p>
                  )}
                </>
              ) : (
                "-"
              ),
          },
        ]}
      />
    </Section>
  );
}
