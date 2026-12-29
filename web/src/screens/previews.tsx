import { Link } from "react-router";

import type { Stack } from "../gen/firekeeper/v1/stack_pb";
import { Notice } from "../live";
import { RouteLink, Rows, Section } from "../parts";
import { State } from "../status";

/** The copies of a stack for pull requests. */
export function Previews({ stack }: { stack: Stack }) {
  if (stack.maximumPreviews === 0 && stack.previews.length === 0) return null;
  return (
    <Section title="Previews">
      {stack.previewsProblem && <Notice kind="warning" title="Firekeeper cannot see the pull requests" text={stack.previewsProblem} />}
      <Rows
        label="Previews"
        rows={stack.previews}
        id={(preview) => preview.stack}
        empty="No pull request is open. The next one gets a copy of this stack."
        columns={[
          {
            title: "Pull request",
            cell: (preview) => (
              <a href={`https://github.com/${preview.repository}/pull/${preview.pullRequest}`} target="_blank" rel="noreferrer">
                {`#${preview.pullRequest} ${preview.title}`}
              </a>
            ),
          },
          { title: "Stack", cell: (preview) => <Link to={`/stacks/${preview.stack}`}>{preview.stack}</Link> },
          {
            title: "State",
            cell: (preview) => {
              if (preview.problem) return <State tone="warning" text={preview.problem} />;
              return preview.closed ? "Stopped" : "Open";
            },
          },
          { title: "Address", cell: (preview) => !preview.closed && preview.url && <RouteLink url={preview.url} /> },
        ]}
      />
    </Section>
  );
}
