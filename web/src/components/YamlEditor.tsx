import { yaml } from "@codemirror/lang-yaml";
import { linter } from "@codemirror/lint";
import { EditorView } from "@codemirror/view";
import CodeMirror from "@uiw/react-codemirror";
import { useSyncExternalStore } from "react";
import { parseDocument } from "yaml";

const dark = window.matchMedia("(prefers-color-scheme: dark)");
const useDark = () =>
  useSyncExternalStore(
    (fn) => {
      dark.addEventListener("change", fn);
      return () => dark.removeEventListener("change", fn);
    },
    () => dark.matches,
  );

const syntax = linter((view) =>
  parseDocument(view.state.doc.toString()).errors.map((e) => {
    const end = view.state.doc.length;
    return { from: Math.min(e.pos[0], end), to: Math.min(e.pos[1], end), severity: "error", message: e.message.split("\n")[0] };
  }),
);

const extensions = [yaml(), syntax, EditorView.lineWrapping];

export default function YamlEditor({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  return <CodeMirror className="yaml" value={value} onChange={onChange} theme={useDark() ? "dark" : "light"} extensions={extensions} height="100%" basicSetup={{ foldGutter: false }} />;
}
