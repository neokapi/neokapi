// @vitest-environment jsdom
import { createRef } from "react";
import { describe, expect, it, vi } from "vite-plus/test";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { CodeRead, StructureRead } from "@neokapi/contract-types";

import { pluralEdit, placeholderTextRuns, setContentOps, type EditionContent } from "../changes";
import { EditionEditPanel, EditionEditor, type EditionEditorHandle } from "../edit";

const codes: Record<string, CodeRead> = {
  "1/": { kind: "placeholder", type: "code:variable", equiv: "count" },
  "2": { kind: "paired", type: "fmt:bold" },
};

const flatSource = { text: 'You have <x id="1/"/> <x id="2"/>files<x id="/2"/>', codes };

const pluralSource = {
  text: '<x id="1/"/> <x id="2"/>files<x id="/2"/>',
  codes,
  structures: [
    {
      path: [0],
      kind: "plural",
      pivot: "count",
      branches: { one: "One file", other: '<x id="1/"/> <x id="2"/>files<x id="/2"/>' },
    },
  ] satisfies StructureRead[],
};

function edition(over: Partial<EditionContent> = {}): EditionContent {
  return {
    ref: { doc: "app.kbf", block: "b1", edition: "nb" },
    rev: "r1",
    text: "",
    codes,
    structures: [],
    ...over,
  };
}

/** The forms the editor shows, in order. */
function shownForms(): string[] {
  return [...document.querySelectorAll('[data-slot="edition-editor-plural-form"]')].map(
    (el) => el.getAttribute("data-form") ?? "",
  );
}

describe("placeholderTextRuns", () => {
  it("names each code by id and type, never by data", () => {
    expect(placeholderTextRuns('Du har <x id="1/"/> <x id="2"/>filer<x id="/2"/>', codes)).toEqual([
      { text: "Du har " },
      { ph: { id: "1", type: "code:variable" } },
      { text: " " },
      { pcOpen: { id: "2", type: "fmt:bold" } },
      { text: "filer" },
      { pcClose: { id: "2", type: "fmt:bold" } },
    ]);
  });

  it("builds one whole-edition set_content carrying the plural", () => {
    const edit = pluralEdit("count", { one: "Én fil", other: '<x id="1/"/> filer' }, codes);
    expect(setContentOps(edition(), [edit])).toEqual([
      {
        op: "set_content",
        at: { doc: "app.kbf", block: "b1", edition: "nb" },
        if_match: "r1",
        runs: [
          {
            plural: {
              pivot: "count",
              forms: {
                one: [{ text: "Én fil" }],
                other: [{ ph: { id: "1", type: "code:variable" } }, { text: " filer" }],
              },
            },
          },
        ],
      },
    ]);
  });
});

describe("EditionEditor: the first translation of a plural message", () => {
  it.each([
    ["pl", ["one", "few", "many", "other"]],
    ["ja", ["other"]],
    ["nb", ["one", "other"]],
  ])("opens %s on its own categories", (locale, forms) => {
    render(
      <EditionEditor
        content={edition({ rev: "absent" })}
        locale={locale}
        reference={pluralSource}
        onChange={vi.fn()}
      />,
    );
    expect(shownForms()).toEqual(forms);
    expect(screen.getByTestId("mode-header-plural").textContent).toContain("count");
    // The source is plural, so the translation is never offered flat.
    expect(screen.queryByTestId("flatten-plural")).toBeNull();
  });

  it("sends nothing until a form is written, then the whole edition as one plural", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    render(
      <EditionEditor
        content={edition({ rev: "absent" })}
        locale="ja"
        reference={pluralSource}
        onChange={onChange}
        handleRef={ref}
      />,
    );
    expect(onChange).not.toHaveBeenCalled();
    act(() => ref.current!.insertText("ファイル"));
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        { runs: [{ plural: { pivot: "count", forms: { other: [{ text: "ファイル" }] } } }] },
      ]),
    );
  });
});

describe("EditionEditor: the first translation of a select", () => {
  it("opens on the source's cases and sends the whole edition as one select", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    render(
      <EditionEditor
        content={edition({ rev: "absent" })}
        locale="nb"
        reference={{
          text: "Guest view",
          codes,
          structures: [
            {
              path: [0],
              kind: "select",
              pivot: "role",
              branches: { admin: '<x id="2"/>Admin<x id="/2"/> view', other: "Guest view" },
            },
          ],
        }}
        onChange={onChange}
        handleRef={ref}
      />,
    );
    const cases = [...document.querySelectorAll('[data-slot="edition-editor-select-case"]')];
    expect(cases.map((el) => el.getAttribute("data-form"))).toEqual(["admin", "other"]);
    act(() => ref.current!.insertText("Gjester"));
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        {
          runs: [{ select: { pivot: "role", cases: { admin: [{ text: "Gjester" }], other: [] } } }],
        },
      ]),
    );
  });
});

describe("EditionEditor: a plural inside a select case", () => {
  const nested = () =>
    edition({
      text: "Gjestevisning",
      structures: [
        {
          path: [0],
          kind: "select",
          pivot: "role",
          branches: { admin: '<x id="1/"/> filer', other: "Gjestevisning" },
        },
        {
          path: [0, { select: "admin" }, 0],
          kind: "plural",
          pivot: "count",
          branches: { one: "Én fil", other: '<x id="1/"/> filer' },
        },
      ],
    });

  it("shows the case that holds the plural as it reads, and edits the plural's forms", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    render(<EditionEditor content={nested()} locale="nb" onChange={onChange} handleRef={ref} />);

    const admin = document.querySelector(
      '[data-slot="edition-editor-select-case"][data-form="admin"]',
    );
    expect(admin?.hasAttribute("data-held")).toBe(true);
    expect(admin?.querySelector('[contenteditable="true"]')).toBeNull();
    expect(shownForms()).toEqual(["one", "other"]);

    const one = document.querySelector<HTMLElement>(
      '[data-slot="edition-editor-plural-form"][data-form="one"]',
    )!;
    fireEvent.focus(one.querySelector('[contenteditable="true"]')!);
    act(() => ref.current!.insertText("!"));
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        { path: [0, { select: "admin" }, 0, { plural: "one" }], text: "Én fil!" },
      ]),
    );
  });

  it("still edits a case that holds no structure", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    render(<EditionEditor content={nested()} locale="nb" onChange={onChange} handleRef={ref} />);
    const other = document.querySelector<HTMLElement>(
      '[data-slot="edition-editor-select"] label [contenteditable="true"]',
    )!;
    fireEvent.focus(other);
    act(() => ref.current!.insertText("!"));
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        { path: [0, { select: "other" }], text: "Gjestevisning!" },
      ]),
    );
  });
});

describe("EditionEditor: a translation of a flat message", () => {
  const flat = () => edition({ text: 'Du har <x id="1/"/> filer' });

  it("makes it plural on a source placeholder, as one whole-edition change", async () => {
    const onChange = vi.fn();
    render(
      <EditionEditor content={flat()} locale="nb" reference={flatSource} onChange={onChange} />,
    );
    fireEvent.click(screen.getByTestId("upgrade-to-plural"));
    expect(shownForms()).toEqual(["one", "other"]);
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        {
          runs: [
            {
              plural: {
                pivot: "count",
                forms: {
                  other: [
                    { text: "Du har " },
                    { ph: { id: "1", type: "code:variable" } },
                    { text: " filer" },
                  ],
                },
              },
            },
          ],
        },
      ]),
    );
  });

  it("flattens back to what was read, which is no change", async () => {
    const onChange = vi.fn();
    render(
      <EditionEditor content={flat()} locale="nb" reference={flatSource} onChange={onChange} />,
    );
    fireEvent.click(screen.getByTestId("upgrade-to-plural"));
    fireEvent.click(await screen.findByTestId("flatten-plural"));
    expect(onChange).toHaveBeenLastCalledWith([]);
    expect(document.querySelector('[data-edition-editor="flat"]')).not.toBeNull();
  });

  it("flattens a plural it reads back to its other form, as the whole edition", () => {
    const onChange = vi.fn();
    const plural = edition({
      text: '<x id="1/"/> filer',
      structures: [
        {
          path: [0],
          kind: "plural",
          pivot: "count",
          branches: { one: "Én fil", other: '<x id="1/"/> filer' },
        },
      ],
    });
    render(
      <EditionEditor content={plural} locale="nb" reference={flatSource} onChange={onChange} />,
    );
    fireEvent.click(screen.getByTestId("flatten-plural"));
    expect(onChange).toHaveBeenLastCalledWith([
      { runs: [{ ph: { id: "1", type: "code:variable" } }, { text: " filer" }] },
    ]);
  });

  it("offers no change of structure on the source itself", () => {
    render(<EditionEditor content={flat()} locale="en" onChange={vi.fn()} />);
    expect(screen.queryByTestId("upgrade-to-plural")).toBeNull();
  });

  // Where two versions of a source text are settled, each can have codes that
  // the other has not.
  it("offers the source each code it lists, and holds it to none it does not have", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    render(
      <EditionEditor
        content={edition({ text: 'Open <x id="2"/>your plan<x id="/2"/>' })}
        locale="en"
        onChange={onChange}
        handleRef={ref}
      />,
    );
    // A code goes in where the person last wrote.
    act(() => ref.current!.insertText(" for "));
    const offered = [0, 1, 2].map((n) => screen.getByTestId(`tag-palette-${n}`));
    expect(screen.queryByTestId("tag-palette-3")).toBeNull();
    expect(screen.queryByText(/missing/i)).toBeNull();
    fireEvent.click(offered[2]);
    await waitFor(() =>
      expect(onChange).toHaveBeenLastCalledWith([
        { text: 'Open <x id="2"/>your plan<x id="/2"/> for <x id="1/"/>' },
      ]),
    );
  });

  it("saves once for an Enter that is held", () => {
    const onSubmit = vi.fn();
    render(
      <EditionEditor
        content={edition({ text: "Hei" })}
        locale="nb"
        onChange={vi.fn()}
        onSubmit={onSubmit}
      />,
    );
    const field = document.querySelector('[contenteditable="true"]')!;
    fireEvent.keyDown(field, { key: "Enter", repeat: true });
    expect(onSubmit).not.toHaveBeenCalled();
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });
});

describe("EditionEditor: closing it", () => {
  it("says nothing of the text once it is gone", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    const { unmount } = render(
      <EditionEditor
        content={edition({ text: "Hei" })}
        locale="nb"
        onChange={onChange}
        handleRef={ref}
      />,
    );
    act(() => ref.current?.insertText(" du"));
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith([{ text: "Hei du" }]));
    onChange.mockClear();
    unmount();
    expect(onChange).not.toHaveBeenCalled();
  });
});

describe("EditionEditPanel: opened on an act of the person", () => {
  const sender = {
    busy: false,
    stale: null,
    gated: null,
    error: null,
    send: vi.fn(),
    reapply: vi.fn(),
    override: vi.fn(),
    discard: vi.fn(),
    clear: vi.fn(),
  };

  it("offers a way out before anything is typed, on Escape too", () => {
    const onCancel = vi.fn();
    render(
      <EditionEditPanel sender={sender} content={edition({ text: "Hei" })} onCancel={onCancel} />,
    );
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(document.querySelector("[contenteditable='true']")!, { key: "Escape" });
    expect(onCancel).toHaveBeenCalledTimes(2);
  });

  it("shows no button until something is typed where the editor stays open", () => {
    render(<EditionEditPanel sender={sender} content={edition({ text: "Hei" })} />);
    expect(screen.queryByRole("button", { name: /Save|Cancel|Revert/ })).toBeNull();
  });
});

describe("EditionEditor: the handle", () => {
  it("inserts text into the open field, as part of the edit", async () => {
    const onChange = vi.fn();
    const ref = createRef<EditionEditorHandle>();
    const { unmount } = render(
      <EditionEditor
        content={edition({ text: "Hei" })}
        locale="nb"
        onChange={onChange}
        handleRef={ref}
      />,
    );
    act(() => ref.current!.insertText(" verden"));
    await waitFor(() => expect(onChange).toHaveBeenLastCalledWith([{ text: "Hei verden" }]));
    unmount();
    expect(ref.current).toBeNull();
  });

  it("writes the field in the language's direction", () => {
    render(<EditionEditor content={edition({ text: "x" })} locale="ar-EG" onChange={vi.fn()} />);
    const editable = document.querySelector<HTMLElement>('[contenteditable="true"]');
    expect(editable?.style.direction).toBe("rtl");
  });
});
