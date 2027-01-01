import { yaml } from "@codemirror/lang-yaml";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { EditorView } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { basicSetup } from "codemirror";
import { useEffect, useRef } from "react";

const theme = EditorView.theme({
  "&": { color: "var(--cds-text-primary)", backgroundColor: "var(--cds-field)", fontSize: "14px" },
  ".cm-content": { fontFamily: "var(--mono)", caretColor: "var(--cds-text-primary)", padding: "12px 0" },
  ".cm-gutters": { backgroundColor: "var(--cds-field)", color: "var(--cds-text-secondary)", border: "none" },
  ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--cds-field-hover)" },
  "&.cm-focused .cm-selectionBackground, .cm-selectionBackground": { backgroundColor: "var(--cds-highlight) !important" },
});

// Only the keys have a color, and it comes from the theme of the page.
const highlight = HighlightStyle.define([
  { tag: [tags.propertyName, tags.definition(tags.propertyName)], color: "var(--cds-link-primary-hover)" },
  { tag: tags.comment, color: "var(--cds-text-secondary)" },
]);

interface EditorProps {
  /** The first text. Later changes come from the user only. */
  start: string;
  change: (text: string) => void;
}

/** The Tab key leaves the editor, so a keyboard user is never trapped in it. */
export function Editor({ start, change }: EditorProps) {
  const place = useRef<HTMLDivElement>(null);
  const latest = useRef(change);
  latest.current = change;
  useEffect(() => {
    const view = new EditorView({
      parent: place.current!,
      state: EditorState.create({
        doc: start,
        extensions: [
          basicSetup,
          yaml(),
          theme,
          syntaxHighlighting(highlight),
          EditorView.lineWrapping,
          EditorView.contentAttributes.of({ "aria-label": "Manifest", tabindex: "0" }),
          EditorView.updateListener.of((update) => update.docChanged && latest.current(update.state.doc.toString())),
        ],
      }),
    });
    return () => view.destroy();
  }, [start]);
  return <div ref={place} className="editor" />;
}
