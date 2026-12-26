import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StreamDiffView } from "../components/StreamDiffView";
import { StreamCreateDialog } from "../components/StreamCreateDialog";
import { StreamEditDialog } from "../components/StreamEditDialog";
import { StreamMergeDialog } from "../components/StreamMergeDialog";
import { StreamSelector } from "../components/StreamSelector";
import type { StreamInfo, StreamDiffResult, StreamMergeResult } from "../types/api";
import { emptyDiff, partOfADiff, sampleDiff } from "../stories/components/fixtures";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function makeStream(overrides: Partial<StreamInfo> = {}): StreamInfo {
  return {
    name: "feature/translations",
    parent: "main",
    base_cursor: 0,
    archived: false,
    locked: false,
    description: "A test stream",
    created_at: "2025-01-01T00:00:00Z",
    created_by: "user1",
    ...overrides,
  };
}

function makeMergeResult(overrides: Partial<StreamMergeResult> = {}): StreamMergeResult {
  return {
    merged_blocks: 5,
    added_blocks: 2,
    modified_blocks: 2,
    removed_blocks: 1,
    ...overrides,
  };
}

// ---------------------------------------------------------------------------
// StreamDiffView
// ---------------------------------------------------------------------------

describe("StreamDiffView", () => {
  const compare = (diff: StreamDiffResult) => {
    const onMore = vi.fn();
    render(
      <StreamDiffView
        diff={diff}
        sourceLocale="en"
        link={(place, stream, props) => (
          <a href={`/${stream}/${place.doc}?${place.block}&${place.edition ?? ""}`} {...props} />
        )}
        onMore={onMore}
      />,
    );
    return onMore;
  };

  it("draws each text in its document, and opens it in the stream that has it", () => {
    compare(sampleDiff);
    const documents = screen.getAllByRole("region");
    expect(documents.map((d) => d.getAttribute("aria-label"))).toEqual([
      "docs/tickets.md",
      "ui/en.json",
    ]);
    const [title, french, norwegian, removed] = within(documents[0]).getAllByRole("listitem");
    expect(within(title).getByRole("link")).toHaveAttribute(
      "href",
      "/feature/translations/docs/tickets.md?h/title&",
    );
    expect(title).not.toHaveTextContent("Only in");
    expect(french).toHaveTextContent(/Tickets and passes.*Billets et abonnements/);
    expect(french).toHaveTextContent("Only in feature/translations");
    // What the parent says is struck out beside what the stream says.
    expect(norwegian.querySelector("del")).toHaveTextContent("billetten");
    expect(norwegian.querySelector("ins")).toHaveTextContent("billett");
    expect(removed).toHaveTextContent("Children under six do not need a ticket.");
    expect(removed).toHaveTextContent("Only in main");
    expect(within(removed).getByRole("link")).toHaveAttribute(
      "href",
      "/main/docs/tickets.md?h/title/p#2&",
    );
    expect(within(documents[1]).getAllByRole("listitem")[0]).toHaveTextContent("Pay amount");
  });

  it("counts every difference, and asks for the ones it does not list", async () => {
    const onMore = compare(partOfADiff);
    expect(screen.getByText("Different").parentElement).toHaveTextContent("214");
    expect(screen.getAllByText("Only in main")[0].parentElement).toHaveTextContent("1");
    await userEvent.setup().click(screen.getByRole("button", { name: "Show 211 more" }));
    expect(onMore).toHaveBeenCalledOnce();
  });

  it("offers no more when it lists them all, and says when there are none", () => {
    compare(sampleDiff);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    compare(emptyDiff);
    expect(
      screen.getByText("feature/translations has the same content as main."),
    ).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// StreamCreateDialog
// ---------------------------------------------------------------------------

describe("StreamCreateDialog", () => {
  const mainStream = makeStream({ name: "main" });
  const devStream = makeStream({ name: "dev" });

  it("renders form fields", () => {
    render(
      <StreamCreateDialog
        streams={[mainStream, devStream]}
        onSubmit={() => {}}
        onClose={() => {}}
        open={true}
      />,
    );
    expect(screen.getByText("Create Stream")).toBeInTheDocument();
    expect(screen.getByText("Name")).toBeInTheDocument();
    expect(screen.getByText("Parent Stream")).toBeInTheDocument();
    expect(screen.getByText("Description")).toBeInTheDocument();
  });

  it("says who can see the stream and offers no choice about it", () => {
    render(
      <StreamCreateDialog
        streams={[mainStream, devStream]}
        onSubmit={() => {}}
        onClose={() => {}}
        open={true}
      />,
    );
    expect(
      screen.getByText("Everyone who can open this project can see this stream."),
    ).toBeInTheDocument();
    // The parent stream is the only choice left.
    expect(screen.getAllByRole("combobox")).toHaveLength(1);
  });

  it("calls onSubmit with form data", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    render(
      <StreamCreateDialog
        streams={[mainStream, devStream]}
        onSubmit={onSubmit}
        onClose={() => {}}
        open={true}
      />,
    );

    const nameInput = screen.getByPlaceholderText("feature/translations");
    await user.type(nameInput, "feature/new");

    const createButton = screen.getByRole("button", { name: "Create" });
    await user.click(createButton);

    expect(onSubmit).toHaveBeenCalledWith({
      name: "feature/new",
      parent: "main",
      description: "",
    });
  });

  it("validates required fields — Create button is disabled when name is empty", () => {
    render(
      <StreamCreateDialog
        streams={[mainStream]}
        onSubmit={() => {}}
        onClose={() => {}}
        open={true}
      />,
    );
    const createButton = screen.getByRole("button", { name: "Create" });
    expect(createButton).toBeDisabled();
  });
});

// ---------------------------------------------------------------------------
// StreamEditDialog
// ---------------------------------------------------------------------------

describe("StreamEditDialog", () => {
  const stream = makeStream({
    name: "feature/edit-me",
    description: "Original description",
  });

  it("renders with existing stream data", () => {
    render(<StreamEditDialog stream={stream} onSubmit={() => {}} onClose={() => {}} open={true} />);
    expect(screen.getByText(/Edit Stream/)).toBeInTheDocument();
    expect(screen.getByText(/feature\/edit-me/)).toBeInTheDocument();
    const descInput = screen.getByPlaceholderText("What is this stream for?");
    expect(descInput).toHaveValue("Original description");
  });

  it("calls onSubmit on save", async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn();
    render(<StreamEditDialog stream={stream} onSubmit={onSubmit} onClose={() => {}} open={true} />);

    const descInput = screen.getByPlaceholderText("What is this stream for?");
    await user.clear(descInput);
    await user.type(descInput, "Updated description");

    const saveButton = screen.getByRole("button", { name: "Save" });
    await user.click(saveButton);

    // The stream is stored as shared, and saving leaves that value alone.
    expect(onSubmit).toHaveBeenCalledWith({ description: "Updated description" });
  });

  it("says who can see the stream and offers no choice about it", () => {
    render(<StreamEditDialog stream={stream} onSubmit={() => {}} onClose={() => {}} open={true} />);
    expect(
      screen.getByText("Everyone who can open this project can see this stream."),
    ).toBeInTheDocument();
    expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// StreamMergeDialog
// ---------------------------------------------------------------------------

describe("StreamMergeDialog", () => {
  it("renders merge confirmation UI", () => {
    render(
      <StreamMergeDialog
        result={makeMergeResult()}
        streamName="feature/done"
        parentName="main"
        onConfirm={() => {}}
        onClose={() => {}}
        open={true}
      />,
    );
    expect(screen.getByText("Merge Stream")).toBeInTheDocument();
    expect(screen.getByText("feature/done")).toBeInTheDocument();
    expect(screen.getByText("main")).toBeInTheDocument();
    expect(screen.getByText("Blocks added")).toBeInTheDocument();
    expect(screen.getByText("Blocks modified")).toBeInTheDocument();
    expect(screen.getByText("Blocks removed")).toBeInTheDocument();
  });

  it("calls onConfirm when merge button clicked", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    render(
      <StreamMergeDialog
        result={makeMergeResult()}
        streamName="feature/done"
        parentName="main"
        onConfirm={onConfirm}
        onClose={() => {}}
        open={true}
      />,
    );

    const confirmButton = screen.getByRole("button", { name: "Confirm Merge" });
    await user.click(confirmButton);

    expect(onConfirm).toHaveBeenCalledOnce();
  });

  it("disables Confirm Merge button when there are no changes", () => {
    render(
      <StreamMergeDialog
        result={makeMergeResult({
          merged_blocks: 0,
          added_blocks: 0,
          modified_blocks: 0,
          removed_blocks: 0,
        })}
        streamName="feature/empty"
        parentName="main"
        onConfirm={() => {}}
        onClose={() => {}}
        open={true}
      />,
    );
    const confirmButton = screen.getByRole("button", { name: "Confirm Merge" });
    expect(confirmButton).toBeDisabled();
  });
});

// ---------------------------------------------------------------------------
// StreamSelector
// ---------------------------------------------------------------------------

describe("StreamSelector", () => {
  const mainStream = makeStream({ name: "main" });
  const devStream = makeStream({ name: "dev" });
  const sharedStream = makeStream({ name: "shared-work" });

  it("renders active stream name", () => {
    render(
      <StreamSelector
        streams={[mainStream, devStream]}
        activeStream={devStream}
        onStreamChange={() => {}}
      />,
    );
    expect(screen.getByText("dev")).toBeInTheDocument();
  });

  it("shows available streams in dropdown", async () => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream, devStream, sharedStream]}
        activeStream={mainStream}
        onStreamChange={() => {}}
      />,
    );

    // Open the dropdown by clicking the trigger
    const trigger = screen.getByText("main");
    await user.click(trigger);

    await waitFor(() => {
      expect(screen.getByText("dev")).toBeInTheDocument();
      expect(screen.getByText("shared-work")).toBeInTheDocument();
    });
  });

  it.each([
    { stream: devStream, merge: true },
    { stream: makeStream({ name: "pr/7", kind: "overlay" }), merge: false },
    { stream: mainStream, merge: false },
  ])("offers to merge $stream.name: $merge", async ({ stream, merge }) => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream, stream]}
        activeStream={stream}
        onStreamChange={() => {}}
        onEditStream={() => {}}
        onMergeStream={() => {}}
      />,
    );
    await user.click(screen.getByRole("button"));
    expect(await screen.findByText("Edit stream")).toBeInTheDocument();
    expect(screen.queryAllByText(/^Merge into/)).toHaveLength(merge ? 1 : 0);
  });

  it.each([
    { defaultStream: undefined, order: ["maindefault", "dev", "shared-work"] },
    { defaultStream: "shared-work", order: ["shared-workdefault", "dev", "maincurrent"] },
  ])("lists the default stream first ($defaultStream), in one list", async (c) => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[devStream, mainStream, makeStream({ name: "old", archived: true }), sharedStream]}
        activeStream={mainStream}
        defaultStream={c.defaultStream}
        onStreamChange={() => {}}
      />,
    );

    await user.click(screen.getByText("main"));

    const items = await screen.findAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual(c.order);
    for (const label of ["Public", "Shared", "Private"]) {
      expect(screen.queryByText(label)).not.toBeInTheDocument();
    }
  });

  it("shows 'default' badge on the default stream", async () => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream, devStream]}
        activeStream={devStream}
        defaultStream="dev"
        onStreamChange={() => {}}
      />,
    );

    await user.click(screen.getByText("dev"));

    await waitFor(() => {
      expect(screen.getByText("default")).toBeInTheDocument();
    });
  });

  it("shows 'default' badge on main when no defaultStream prop", async () => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream, devStream]}
        activeStream={devStream}
        onStreamChange={() => {}}
      />,
    );

    await user.click(screen.getByText("dev"));

    await waitFor(() => {
      expect(screen.getByText("default")).toBeInTheDocument();
    });
  });

  it("does not show 'current' badge when active stream is the default", async () => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream, devStream]}
        activeStream={devStream}
        defaultStream="dev"
        onStreamChange={() => {}}
      />,
    );

    await user.click(screen.getByText("dev"));

    await waitFor(() => {
      expect(screen.getByText("default")).toBeInTheDocument();
      expect(screen.queryByText("current")).not.toBeInTheDocument();
    });
  });

  it("shows 'Create stream' option when onCreateStream is provided", async () => {
    const user = userEvent.setup();
    render(
      <StreamSelector
        streams={[mainStream]}
        activeStream={mainStream}
        onStreamChange={() => {}}
        onCreateStream={() => {}}
      />,
    );

    const trigger = screen.getByText("main");
    await user.click(trigger);

    await waitFor(() => {
      expect(screen.getByText("Create stream")).toBeInTheDocument();
    });
  });
});
