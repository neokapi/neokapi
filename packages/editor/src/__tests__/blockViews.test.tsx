// @vitest-environment jsdom
import { describe, it, expect, vi } from "vite-plus/test";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Run } from "@neokapi/kapi-format";
import type { SpanInfo } from "@neokapi/ui-primitives";
import type { EditorEntity, EditorTermMatch } from "../model";
import {
  EntityMarkPopover,
  EntityPopover,
  FormatVocabularyBadge,
  FormattedSourceDisplay,
  MarkedSource,
  SourceCellDisplay,
  VocabularyExplorer,
} from "../views";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function span(
  spanType: "opening" | "closing" | "placeholder",
  type: string,
  data: string,
  id = "1",
): SpanInfo {
  return { span_type: spanType, type, id, data };
}

// Runs with inline codes, for the displays that read a block's content.
const boldOpen: Run = { pcOpen: { id: "1", type: "fmt:bold", data: "<b>", equiv: "b" } };
const boldClose: Run = { pcClose: { id: "1", type: "fmt:bold", data: "</b>", equiv: "b" } };
const lineBreak: Run = { ph: { id: "2", type: "struct:break", data: "<br/>", equiv: "br" } };

function termMatch(overrides: Partial<EditorTermMatch> = {}): EditorTermMatch {
  return {
    source_term: "hello",
    target_terms: ["hola"],
    domain: "",
    status: "preferred",
    start: 0,
    end: 5,
    ...overrides,
  };
}

function entity(overrides: Partial<EditorEntity> = {}): EditorEntity {
  return {
    key: "e1",
    text: "Acme",
    type: "entity:organization",
    start: 0,
    end: 4,
    dnt: false,
    ...overrides,
  };
}
// ---------------------------------------------------------------------------
// MarkedSource
// ---------------------------------------------------------------------------

describe("MarkedSource", () => {
  async function renderComponent(props: Parameters<typeof MarkedSource>[0]) {
    return render(<MarkedSource {...props} />);
  }

  it("renders plain text when no matches", async () => {
    const { container } = await renderComponent({
      text: "Hello world",
      termMatches: [],
    });
    expect(container.textContent).toBe("Hello world");
  });

  it("renders empty string for empty text", async () => {
    const { container } = await renderComponent({
      text: "",
      termMatches: [],
    });
    expect(container.textContent).toBe("");
  });

  it("highlights term matches with title tooltip", async () => {
    const { container } = await renderComponent({
      text: "Say hello friend",
      termMatches: [
        termMatch({
          source_term: "hello",
          target_terms: ["hola"],
          start: 4,
          end: 9,
          status: "preferred",
        }),
      ],
    });
    const highlighted = container.querySelector(".underline.decoration-dotted");
    expect(highlighted).not.toBeNull();
    expect(highlighted!.textContent).toBe("hello");
    expect(highlighted!.getAttribute("title")).toContain("hola");
  });

  it("highlights entity with entity type label in title", async () => {
    const { container } = await renderComponent({
      text: "Visit Acme Corp today",
      termMatches: [],
      entities: [entity({ text: "Acme Corp", type: "entity:organization", start: 6, end: 15 })],
    });
    expect(container.textContent).toContain("Acme Corp");
    const entitySpan = container.querySelector("[title]");
    expect(entitySpan).not.toBeNull();
    expect(entitySpan!.getAttribute("title")).toContain("Organization");
  });

  // Offsets arrive as UTF-8 byte offsets, so a non-ASCII character ahead of the
  // mark shifts every string index past it. "Café " is six bytes and five
  // characters.
  it("locates a term reported in byte offsets after a non-ASCII character", async () => {
    const { container } = await renderComponent({
      text: "Café hello friend",
      termMatches: [termMatch({ source_term: "hello", start: 6, end: 11 })],
    });
    const highlighted = container.querySelector(".underline.decoration-dotted");
    expect(highlighted).not.toBeNull();
    expect(highlighted!.textContent).toBe("hello");
  });

  // The kit's flattener cuts on overlap with the innermost mark winning, so a
  // term inside an entity is drawn rather than dropped.
  it("draws a term nested inside an entity", async () => {
    const { container } = await renderComponent({
      text: "Visit Acme Corp today",
      termMatches: [termMatch({ source_term: "Corp", start: 11, end: 15 })],
      entities: [entity({ text: "Acme Corp", type: "entity:organization", start: 6, end: 15 })],
    });
    const highlighted = container.querySelector(".underline.decoration-dotted");
    expect(highlighted).not.toBeNull();
    expect(highlighted!.textContent).toBe("Corp");
    expect(container.querySelector("[data-entity-key='e1']")).not.toBeNull();
    expect(container.textContent).toBe("Visit Acme Corp today");
  });
});

// ---------------------------------------------------------------------------
// FormattedSourceDisplay
// ---------------------------------------------------------------------------

describe("FormattedSourceDisplay", () => {
  async function renderComponent(props: Parameters<typeof FormattedSourceDisplay>[0]) {
    return render(<FormattedSourceDisplay {...props} />);
  }

  it("renders plain text with no codes", async () => {
    const { container } = await renderComponent({ runs: [{ text: "Hello world" }] });
    expect(container.textContent).toBe("Hello world");
  });

  it("renders text with bold formatting applied", async () => {
    const { container } = await renderComponent({ runs: [boldOpen, { text: "bold" }, boldClose] });
    expect(container.textContent).toBe("bold");
  });

  it("renders empty text", async () => {
    const { container } = await renderComponent({ runs: [] });
    expect(container.textContent).toBe("");
  });
});

// ---------------------------------------------------------------------------
// SourceCellDisplay
// ---------------------------------------------------------------------------

describe("SourceCellDisplay", () => {
  async function renderComponent(props: Parameters<typeof SourceCellDisplay>[0]) {
    return render(<SourceCellDisplay {...props} />);
  }

  it("renders plain text with no codes", async () => {
    const { container } = await renderComponent({ runs: [{ text: "Hello world" }] });
    expect(container.textContent).toBe("Hello world");
  });

  it("renders text segments and tag chips for runs with codes", async () => {
    const { container } = await renderComponent({
      runs: [{ text: "before " }, boldOpen, { text: "bold" }, boldClose, { text: " after" }],
    });
    expect(container.textContent).toContain("before");
    expect(container.textContent).toContain("bold");
    expect(container.textContent).toContain("after");
    const chips = container.querySelectorAll("[data-tag-chip]");
    expect(chips.length).toBe(2);
  });

  it("renders entity highlights on text segments", async () => {
    const entities: EditorEntity[] = [
      entity({ text: "hello", type: "entity:person", start: 0, end: 5 }),
    ];
    const { container } = await renderComponent({
      runs: [{ text: "hello world" }],
      entities,
    });
    const entityEl = container.querySelector("[title]");
    expect(entityEl).not.toBeNull();
    expect(entityEl!.getAttribute("title")).toContain("person");
  });
});

// ---------------------------------------------------------------------------
// FormatVocabularyBadge
// ---------------------------------------------------------------------------

describe("FormatVocabularyBadge", () => {
  async function renderComponent(props: Parameters<typeof FormatVocabularyBadge>[0]) {
    return render(<FormatVocabularyBadge {...props} />);
  }

  it("returns null when the runs hold no code", async () => {
    const { container } = await renderComponent({ runs: [{ text: "plain" }] });
    expect(container.innerHTML).toBe("");
  });

  it("renders tag count for runs with codes", async () => {
    const { container } = await renderComponent({
      runs: [boldOpen, { text: "a" }, boldClose, lineBreak],
    });
    expect(container.textContent).toContain("3 tags");
  });

  it("calls onClick when clicked", async () => {
    const user = userEvent.setup();
    const onClick = vi.fn();
    await renderComponent({ runs: [boldOpen], onClick });
    const button = screen.getByRole("button");
    await user.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("shows singular 'tag' for a single code", async () => {
    const { container } = await renderComponent({ runs: [{ text: "a" }, lineBreak] });
    expect(container.textContent).toContain("1 tag");
    expect(container.textContent).not.toContain("1 tags");
  });
});

// ---------------------------------------------------------------------------
// EntityPopover
// ---------------------------------------------------------------------------

describe("EntityPopover", () => {
  async function renderComponent(props: Parameters<typeof EntityPopover>[0]) {
    return render(<EntityPopover {...props} />);
  }

  it("renders entity text and type selector", async () => {
    await renderComponent({
      entity: entity({ text: "Acme Corp" }),
      onClose: vi.fn(),
    });
    expect(screen.getByText("Acme Corp")).toBeInTheDocument();
    expect(screen.getByLabelText("Do Not Translate")).toBeInTheDocument();
  });

  it("shows Delete button when onDelete is provided", async () => {
    await renderComponent({
      entity: entity(),
      onClose: vi.fn(),
      onDelete: vi.fn(),
    });
    expect(screen.getByText("Delete")).toBeInTheDocument();
  });

  it("shows Promote button when onPromote is provided", async () => {
    await renderComponent({
      entity: entity(),
      onClose: vi.fn(),
      onPromote: vi.fn(),
    });
    expect(screen.getByText("Promote")).toBeInTheDocument();
  });

  it("calls onDelete and onClose when Delete is clicked", async () => {
    const user = userEvent.setup();
    const onDelete = vi.fn();
    const onClose = vi.fn();
    const e = entity({ key: "ent-99" });
    await renderComponent({ entity: e, onClose, onDelete });
    await user.click(screen.getByText("Delete"));
    expect(onDelete).toHaveBeenCalledWith("ent-99");
    expect(onClose).toHaveBeenCalled();
  });

  it("calls onPromote and onClose when Promote is clicked", async () => {
    const user = userEvent.setup();
    const onPromote = vi.fn();
    const onClose = vi.fn();
    const e = entity({ key: "ent-7" });
    await renderComponent({ entity: e, onClose, onPromote });
    await user.click(screen.getByText("Promote"));
    expect(onPromote).toHaveBeenCalledWith("ent-7");
    expect(onClose).toHaveBeenCalled();
  });
});

// ---------------------------------------------------------------------------
// EntityMarkPopover
// ---------------------------------------------------------------------------

describe("EntityMarkPopover", () => {
  async function renderComponent(props: Parameters<typeof EntityMarkPopover>[0]) {
    return render(<EntityMarkPopover {...props} />);
  }

  it("renders selected text and Mark Entity button", async () => {
    await renderComponent({
      text: "Acme",
      start: 0,
      end: 4,
      position: { x: 100, y: 100 },
      onConfirm: vi.fn(),
      onCancel: vi.fn(),
    });
    expect(screen.getByText("Mark Entity")).toBeInTheDocument();
    expect(screen.getByText("Cancel")).toBeInTheDocument();
  });

  it("calls onCancel when Cancel is clicked", async () => {
    const user = userEvent.setup();
    const onCancel = vi.fn();
    await renderComponent({
      text: "Test",
      start: 0,
      end: 4,
      position: { x: 0, y: 0 },
      onConfirm: vi.fn(),
      onCancel,
    });
    await user.click(screen.getByText("Cancel"));
    expect(onCancel).toHaveBeenCalledOnce();
  });

  it("calls onConfirm with selected type when Mark Entity is clicked", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    await renderComponent({
      text: "Berlin",
      start: 0,
      end: 6,
      position: { x: 0, y: 0 },
      onConfirm,
      onCancel: vi.fn(),
    });
    await user.click(screen.getByText("Mark Entity"));
    expect(onConfirm).toHaveBeenCalledWith("entity:other", false);
  });
});

// ---------------------------------------------------------------------------
// VocabularyExplorer
// ---------------------------------------------------------------------------

describe("VocabularyExplorer", () => {
  async function renderComponent(props: Parameters<typeof VocabularyExplorer>[0] = {}) {
    return render(<VocabularyExplorer {...props} />);
  }

  it("renders category groups from the vocabulary registry", async () => {
    const { container } = await renderComponent();
    const categoryButtons = container.querySelectorAll("button");
    expect(categoryButtons.length).toBeGreaterThan(0);
  });

  it("expands a category when its header is clicked", async () => {
    const user = userEvent.setup();
    const { container } = await renderComponent();
    const firstButton = container.querySelector("button")!;
    await user.click(firstButton);
    const chips = container.querySelectorAll("[data-tag-chip]");
    expect(chips.length).toBeGreaterThan(0);
  });
});
