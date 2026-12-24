import { act } from "@testing-library/react";
import { expect } from "vite-plus/test";

/** Rewrites the words in an open editor. jsdom sends it no typing. */
export function rewrite(field: Element | null, from: string, to: string) {
  const { __lexicalEditor: editor } = field as unknown as {
    __lexicalEditor: {
      getEditorState(): { toJSON(): unknown };
      parseEditorState(json: string): unknown;
      setEditorState(state: unknown): void;
    };
  };
  const state = JSON.stringify(editor.getEditorState().toJSON());
  expect(state).toContain(from);
  act(() => editor.setEditorState(editor.parseEditorState(state.replace(from, to))));
}
