import { forwardRef, useEffect, useImperativeHandle, useRef } from "react";
import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, startCompletion, type Completion, type CompletionContext, type CompletionResult } from "@codemirror/autocomplete";
import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { sql, PLSQL } from "@codemirror/lang-sql";
import { bracketMatching, HighlightStyle, indentUnit, syntaxHighlighting } from "@codemirror/language";
import { EditorState, Prec } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLine, highlightActiveLineGutter, keymap, lineNumbers, placeholder } from "@codemirror/view";
import { tags } from "@lezer/highlight";

export interface SqlEditorHandle {
  /** 当前选中的文本。 */
  selection(): string;
  /** 光标位置（UTF-16 偏移，和后端拆分语句的偏移一致）。 */
  caretOffset(): number;
  /** 主动弹出补全列表。 */
  triggerSuggest(): void;
  focus(): void;
}

interface SqlEditorProps {
  value: string;
  onChange: (value: string) => void;
  onExecute: () => void;
  complete: (context: CompletionContext) => CompletionResult | null;
  autoFocus?: boolean;
}

const highlight = HighlightStyle.define([
  { tag: tags.keyword, color: "var(--sql-keyword)", fontWeight: "600" },
  { tag: [tags.string, tags.special(tags.string)], color: "var(--sql-string)" },
  { tag: [tags.comment, tags.lineComment, tags.blockComment], color: "var(--sql-comment)", fontStyle: "italic" },
  { tag: [tags.number, tags.bool, tags.null], color: "var(--sql-number)" },
  { tag: [tags.standard(tags.name), tags.typeName, tags.function(tags.name)], color: "var(--sql-predefined)" }
]);

const theme = EditorView.theme({
  "&": { height: "100%", fontSize: "13px", backgroundColor: "var(--editor-bg)", color: "var(--editor-fg)" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "21px" },
  ".cm-content": { padding: "10px 0", caretColor: "var(--editor-cursor)" },
  ".cm-line": { padding: "0 16px 0 8px" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--editor-cursor)", borderLeftWidth: "2px" },
  ".cm-gutters": { backgroundColor: "var(--editor-bg)", color: "var(--editor-line-number)", border: "none" },
  ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--editor-line-number-active)" },
  ".cm-activeLine": { backgroundColor: "transparent" },
  "&.cm-focused .cm-activeLine": { backgroundColor: "var(--editor-line-highlight)" },
  "&:not(.cm-focused) .cm-activeLineGutter": { color: "var(--editor-line-number)" },
  ".cm-placeholder": { fontFamily: "var(--font-sans)", color: "var(--text-4)" },
  ".cm-lineNumbers .cm-gutterElement": { padding: "0 8px 0 18px", fontSize: "11.5px" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, ::selection": { backgroundColor: "var(--editor-selection) !important" },
  ".cm-matchingBracket": { backgroundColor: "var(--accent-soft)", outline: "1px solid var(--accent-ring)", borderRadius: "2px" },
  ".cm-tooltip": { border: "none", backgroundColor: "var(--bg-menu)", borderRadius: "9px", overflow: "hidden", boxShadow: "var(--shadow-popover)", backdropFilter: "blur(20px) saturate(1.5)" },
  ".cm-tooltip-autocomplete > ul": { padding: "4px", maxHeight: "264px", fontFamily: "var(--font-mono)", fontSize: "12.5px" },
  ".cm-tooltip-autocomplete > ul > li": { padding: "2px 8px", lineHeight: "22px", borderRadius: "5px", color: "var(--text-1)" },
  ".cm-tooltip-autocomplete > ul > li[aria-selected]": { backgroundColor: "var(--accent)", color: "#fff" },
  ".cm-tooltip-autocomplete > ul > li[aria-selected] .cm-completionDetail": { color: "rgba(255, 255, 255, .8)", opacity: "1" },
  ".cm-completionIcon": { width: "1.2em", paddingRight: "6px", opacity: "0.55" },
  ".cm-completionDetail": { marginLeft: "12px", color: "var(--text-3)", opacity: "1", fontStyle: "normal", fontFamily: "var(--font-sans)", fontSize: "11.5px" },
  ".cm-completionMatchedText": { textDecoration: "none", fontWeight: "700" }
});

/** 输入法误输“。”时，仅在“模式名。”的位置替换成英文点号并继续联想。 */
const normalizeChineseDot = EditorView.inputHandler.of((view, from, to, text) => {
  if (text !== "。") return false;
  const line = view.state.doc.lineAt(from);
  const prefix = line.text.slice(0, from - line.from);
  if (!/[A-Za-z_][A-Za-z0-9_$]*$/.test(prefix)) return false;
  view.dispatch({ changes: { from, to, insert: "." }, selection: { anchor: from + 1 }, userEvent: "input.type" });
  startCompletion(view);
  return true;
});

export const SqlEditor = forwardRef<SqlEditorHandle, SqlEditorProps>(function SqlEditor({ value, onChange, onExecute, complete, autoFocus = true }, ref) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const viewRef = useRef<EditorView | null>(null);
  const callbacks = useRef({ onChange, onExecute, complete });
  callbacks.current = { onChange, onExecute, complete };

  useEffect(() => {
    const view = new EditorView({
      parent: hostRef.current!,
      state: EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(),
          highlightActiveLine(),
          highlightActiveLineGutter(),
          drawSelection(),
          history(),
          bracketMatching(),
          closeBrackets(),
          indentUnit.of("    "),
          EditorState.tabSize.of(4),
          sql({ dialect: PLSQL }),
          syntaxHighlighting(highlight),
          autocompletion({ override: [context => callbacks.current.complete(context)], activateOnTyping: true, maxRenderedOptions: 200 }),
          Prec.highest(keymap.of([{ key: "Mod-Enter", run: () => { callbacks.current.onExecute(); return true; } }])),
          keymap.of([...closeBracketsKeymap, ...completionKeymap, ...defaultKeymap, ...historyKeymap, indentWithTab]),
          normalizeChineseDot,
          placeholder("输入 SQL，⌘↵ 执行光标所在语句"),
          theme,
          EditorView.updateListener.of(update => {
            if (update.docChanged) callbacks.current.onChange(update.state.doc.toString());
          })
        ]
      })
    });
    viewRef.current = view;
    if (autoFocus) view.focus();
    return () => { view.destroy(); viewRef.current = null; };
    // 编辑器只创建一次；后续的外部取值变化由下面的 effect 同步。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    const view = viewRef.current;
    if (!view || view.state.doc.toString() === value) return;
    view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: value } });
  }, [value]);

  useImperativeHandle(ref, () => ({
    selection() {
      const view = viewRef.current;
      if (!view) return "";
      return view.state.selection.ranges.map(range => view.state.sliceDoc(range.from, range.to)).join("\n");
    },
    caretOffset() {
      return viewRef.current?.state.selection.main.head ?? 0;
    },
    triggerSuggest() {
      const view = viewRef.current;
      if (view?.hasFocus) startCompletion(view);
    },
    focus() {
      viewRef.current?.focus();
    }
  }), []);

  return <div className="sql-editor-host" ref={hostRef} />;
});

export type { Completion, CompletionContext, CompletionResult };
