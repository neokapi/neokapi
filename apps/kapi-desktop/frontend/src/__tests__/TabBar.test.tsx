import { render, screen } from "./testUtils";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vite-plus/test";
import { TabBar } from "../components/TabBar";

const defaultProps = {
  onSelect: vi.fn(),
  onSelectAll: vi.fn(),
  onClose: vi.fn(),
  onRename: vi.fn(),
};

describe("TabBar", () => {
  const tabs = [
    { id: "1", name: "Project A", path: "/a/kapi.yaml" },
    { id: "2", name: "Project B", path: "/b/kapi.yaml" },
  ];

  it("renders tab names", () => {
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} />);
    expect(screen.getByText("Project A")).toBeInTheDocument();
    expect(screen.getByText("Project B")).toBeInTheDocument();
  });

  it("calls onSelect when clicking a tab", async () => {
    const onSelect = vi.fn();
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} onSelect={onSelect} />);
    await userEvent.click(screen.getByText("Project B"));
    expect(onSelect).toHaveBeenCalledWith("2");
  });

  it("calls onClose when clicking close button", async () => {
    const onClose = vi.fn();
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} onClose={onClose} />);
    await userEvent.click(screen.getByLabelText("Close Project A"));
    expect(onClose).toHaveBeenCalledWith("1");
  });

  it("starts with All projects, which cannot be closed or renamed", async () => {
    const onSelectAll = vi.fn();
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} onSelectAll={onSelectAll} />);
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual([
      "All projects",
      "Project A",
      "Project B",
    ]);
    const all = screen.getByRole("tab", { name: "All projects" });
    expect(all.querySelector("button")).toBeNull();
    all.focus();
    await userEvent.keyboard("{F2}");
    expect(screen.queryByLabelText("Rename project")).not.toBeInTheDocument();
    await userEvent.click(all);
    expect(onSelectAll).toHaveBeenCalledOnce();
  });

  it("marks All projects while no project is picked, and with none open", () => {
    const { rerender } = render(<TabBar tabs={tabs} activeTabID={null} {...defaultProps} />);
    const all = () => screen.getByRole("tab", { name: "All projects" });
    expect(all()).toHaveAttribute("aria-selected", "true");
    rerender(<TabBar tabs={[]} activeTabID={null} {...defaultProps} />);
    expect(screen.getAllByRole("tab")).toHaveLength(1);
    expect(all()).toHaveAttribute("tabindex", "0");
  });

  it("highlights active tab", () => {
    render(<TabBar tabs={tabs} activeTabID="2" {...defaultProps} />);
    const activeTab = screen.getByText("Project B").closest("div");
    expect(activeTab?.className).toContain("font-semibold");
  });

  it("enters edit mode on double-click", async () => {
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} />);
    await userEvent.dblClick(screen.getByText("Project A"));
    expect(screen.getByLabelText("Rename project")).toBeInTheDocument();
    expect(screen.getByLabelText("Rename project")).toHaveValue("Project A");
  });

  it("calls onRename on Enter", async () => {
    const onRename = vi.fn();
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} onRename={onRename} />);
    await userEvent.dblClick(screen.getByText("Project A"));
    const input = screen.getByLabelText("Rename project");
    await userEvent.clear(input);
    await userEvent.type(input, "New Name{Enter}");
    expect(onRename).toHaveBeenCalledWith("1", "New Name");
  });

  it("exposes a tablist with tab roles and roving tabindex", () => {
    render(<TabBar tabs={tabs} activeTabID="2" {...defaultProps} />);
    expect(screen.getByRole("tablist")).toBeInTheDocument();
    const tabEls = screen.getAllByRole("tab");
    // Only the picked tab is in the tab order.
    expect(tabEls.map((tab) => tab.getAttribute("tabindex"))).toEqual(["-1", "-1", "0"]);
    expect(tabEls[2]).toHaveAttribute("aria-selected", "true");
  });

  it("selects the focused tab on Enter", async () => {
    const onSelect = vi.fn();
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} onSelect={onSelect} />);
    const tabEls = screen.getAllByRole("tab");
    tabEls[2].focus();
    await userEvent.keyboard("{Enter}");
    expect(onSelect).toHaveBeenCalledWith("2");
  });

  it("moves selection with the arrow keys, All projects included", async () => {
    const onSelect = vi.fn();
    const onSelectAll = vi.fn();
    render(
      <TabBar
        tabs={tabs}
        activeTabID="1"
        {...defaultProps}
        onSelect={onSelect}
        onSelectAll={onSelectAll}
      />,
    );
    const tabEls = screen.getAllByRole("tab");
    tabEls[1].focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onSelect).toHaveBeenLastCalledWith("2");
    expect(tabEls[2]).toHaveFocus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onSelectAll).toHaveBeenCalledOnce();
    expect(tabEls[0]).toHaveFocus();
  });

  it("enters edit mode on F2", async () => {
    render(<TabBar tabs={tabs} activeTabID="1" {...defaultProps} />);
    screen.getAllByRole("tab")[1].focus();
    await userEvent.keyboard("{F2}");
    expect(screen.getByLabelText("Rename project")).toBeInTheDocument();
  });
});
