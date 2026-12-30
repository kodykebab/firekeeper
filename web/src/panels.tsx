import { Tab, TabList, TabPanel, TabPanels, Tabs } from "@carbon/react";
import { type ReactNode, useState } from "react";
import { useSearchParams } from "react-router";

export interface Panel {
  title: string;
  content: ReactNode;
}

/** The parts of a long screen, one at a time. The address names the open one. */
export function Panels({ label, start, panels }: { label: string; start?: string; panels: Panel[] }) {
  const [parameters, setParameters] = useSearchParams();
  // New data must not move the user to another panel.
  const [first] = useState(start ?? panels[0].title);
  const wanted = parameters.get("tab") ?? first.toLowerCase();
  const selected = Math.max(0, panels.findIndex(({ title }) => title.toLowerCase() === wanted));
  if (panels.length === 1) return <div className="board">{panels[0].content}</div>;
  return (
    <div className="board">
      <Tabs selectedIndex={selected} onChange={({ selectedIndex }) => setParameters({ tab: panels[selectedIndex].title.toLowerCase() }, { replace: true })}>
        <TabList aria-label={label}>
          {panels.map(({ title }) => (
            <Tab key={title}>{title}</Tab>
          ))}
        </TabList>
        <TabPanels>
          {panels.map(({ title, content }, index) => (
            // The first panel stays when it is hidden, because an open terminal in it must not end.
            <TabPanel key={title}>{(index === 0 || index === selected) && content}</TabPanel>
          ))}
        </TabPanels>
      </Tabs>
    </div>
  );
}
