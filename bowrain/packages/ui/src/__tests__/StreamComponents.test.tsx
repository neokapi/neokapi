import { describe, it, expect, vi } from "vite-plus/test";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StreamDiffView } from "../components/StreamDiffView";
import { StreamCreateDialog } from "../components/StreamCreateDialog";
import { StreamEditDialog } from "../components/StreamEditDialog";
import { StreamMergeDialog } from "../components/StreamMergeDialog";
import { StreamSelector } from "../components/StreamSelector";
import type {
  StreamInfo,
  StreamDiffResult,
  BlockChangeInfo,
  StreamMergeResult,
} from "../types/api";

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

function makeDiff(overrides: Partial<StreamDiffResult> = {}): StreamDiffResult {
  return {
    stream_name: "feature/translations",
    parent_name: "main",
    changes: [],
    ...overrides,
  };
}

function makeChange(overrides: Partial<BlockChangeInfo> = {}): BlockChangeInfo {
  return {
    block_id: "block-1",
    change_type: "added",
    old_hash: "abc1234567890",
    new_hash: "def9876543210",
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
  it("shows 'No differences' message when changes array is empty", () => {
    render(<StreamDiffView diff={makeDiff()} />);
    expect(screen.getByText(/No differences/)).toBeInTheDocument();
  });

  it("renders stream names", () => {
    const diff = makeDiff({
      stream_name: "feature/a",
      parent_name: "main",
      changes: [makeChange()],
    });
    render(<StreamDiffView diff={diff} />);
    expect(screen.getByText("feature/a")).toBeInTheDocument();
    expect(screen.getByText("main")).toBeInTheDocument();
  });

  it("renders change counts", () => {
    const diff = makeDiff({
      changes: [makeChange(), makeChange({ block_id: "block-2" })],
    });
    render(<StreamDiffView diff={diff} />);
    expect(screen.getByText("2 changes")).toBeInTheDocument();
  });

  it("renders singular 'change' for a single change", () => {
    const diff = makeDiff({ changes: [makeChange()] });
    render(<StreamDiffView diff={diff} />);
    expect(screen.getByText("1 change")).toBeInTheDocument();
  });

  it("groups changes by type with labels", () => {
    const diff = makeDiff({
      changes: [
        makeChange({ block_id: "b1", change_type: "added" }),
        makeChange({ block_id: "b2", change_type: "modified" }),
        makeChange({ block_id: "b3", change_type: "removed" }),
      ],
    });
    render(<StreamDiffView diff={diff} />);
    expect(screen.getByText("Added (1)")).toBeInTheDocument();
    expect(screen.getByText("Modified (1)")).toBeInTheDocument();
    expect(screen.getByText("Removed (1)")).toBeInTheDocument();
  });

  it("renders block IDs and hash prefixes", () => {
    const diff = makeDiff({
      changes: [
        makeChange({
          block_id: "block-42",
          change_type: "modified",
          old_hash: "abc1234567890",
          new_hash: "def9876543210",
        }),
      ],
    });
    render(<StreamDiffView diff={diff} />);
    expect(screen.getByText("block-42")).toBeInTheDocument();
    // Hashes are sliced to 7 chars, joined by arrow
    expect(screen.getByText(/abc1234/)).toBeInTheDocument();
    expect(screen.getByText(/def9876/)).toBeInTheDocument();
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
