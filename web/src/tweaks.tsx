import { useEffect, useState } from "react";

const axes = { density: ["relaxed", "compact"], facts: ["columns", "rows"] };

/** Compares variants of the design. Only the development server shows it. */
export default function Tweaks() {
  const [chosen, setChosen] = useState<Record<string, string>>({ density: "relaxed", facts: "columns" });
  useEffect(() => {
    Object.assign(document.documentElement.dataset, chosen);
  }, [chosen]);
  return (
    <aside className="tweaks" aria-label="Tweaks">
      {Object.entries(axes).map(([axis, options]) => (
        <label key={axis}>
          {axis}
          <select value={chosen[axis]} onChange={(event) => setChosen({ ...chosen, [axis]: event.target.value })}>
            {options.map((option) => (
              <option key={option}>{option}</option>
            ))}
          </select>
        </label>
      ))}
    </aside>
  );
}
