import { useState, useRef, useEffect, type KeyboardEvent } from "react";
import { X } from "lucide-react";
import { Button, SimpleTooltip } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { TabInfo } from "../types/api";

interface TabBarProps {
  /** The open projects, in the order they were opened. */
  tabs: TabInfo[];
  /** The project picked, or null while "All projects" is. */
  activeTabID: string | null;
  onSelect: (tabID: string) => void;
  /** Pick "All projects". */
  onSelectAll: () => void;
  onClose: (tabID: string) => void;
  onRename: (tabID: string, name: string) => void;
}

/** The key "All projects" has among the tabs. A project's id is never empty. */
const ALL = "";

/**
 * Which project the pages are about: "All projects" first, which is always
 * there and cannot be closed or renamed, then a tab for each open project.
 */
export function TabBar({
  tabs,
  activeTabID,
  onSelect,
  onSelectAll,
  onClose,
  onRename,
}: TabBarProps) {
  const [editingID, setEditingID] = useState<string | null>(null);
  const [editValue, setEditValue] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const tabRefs = useRef(new Map<string, HTMLDivElement>());

  useEffect(() => {
    if (editingID && inputRef.current) {
      inputRef.current.focus();
      inputRef.current.select();
    }
  }, [editingID]);

  const startEditing = (tab: TabInfo) => {
    onSelect(tab.id);
    setEditingID(tab.id);
    setEditValue(tab.name);
  };

  const commitRename = () => {
    if (editingID && editValue.trim()) {
      onRename(editingID, editValue.trim());
    }
    setEditingID(null);
  };

  const focusTab = (id: string) => {
    tabRefs.current.get(id)?.focus();
  };

  const ids = [ALL, ...tabs.map((tab) => tab.id)];
  const select = (id: string) => (id === ALL ? onSelectAll() : onSelect(id));

  // Automatic-activation tablist: arrow keys both move focus and select, Enter/
  // Space select the focused tab, F2 renames a project's.
  const handleTabKeyDown = (event: KeyboardEvent<HTMLDivElement>, id: string) => {
    if (id !== ALL && editingID === id) return; // the rename input owns keys while editing
    const index = ids.indexOf(id);
    const move = (next: string) => {
      event.preventDefault();
      select(next);
      focusTab(next);
    };
    switch (event.key) {
      case "Enter":
      case " ":
        event.preventDefault();
        select(id);
        break;
      case "ArrowRight":
      case "ArrowDown":
        move(ids[(index + 1) % ids.length]);
        break;
      case "ArrowLeft":
      case "ArrowUp":
        move(ids[(index - 1 + ids.length) % ids.length]);
        break;
      case "Home":
        move(ids[0]);
        break;
      case "End":
        move(ids[ids.length - 1]);
        break;
      case "F2": {
        const tab = tabs.find((x) => x.id === id);
        if (!tab) break;
        event.preventDefault();
        startEditing(tab);
        break;
      }
    }
  };

  // Roving tabindex: exactly one tab is in the tab order at a time, the picked
  // one. The attributes every tab shares, "All projects" included.
  const picked = activeTabID ?? ALL;
  const tabProps = (id: string) => ({
    ref: (el: HTMLDivElement | null) => {
      if (el) tabRefs.current.set(id, el);
      else tabRefs.current.delete(id);
    },
    role: "tab",
    "aria-selected": id === picked,
    tabIndex: id === picked ? 0 : -1,
    onClick: () => select(id),
    onKeyDown: (e: KeyboardEvent<HTMLDivElement>) => handleTabKeyDown(e, id),
  });
  const look = (id: string) =>
    id === picked
      ? "bg-border text-foreground font-semibold"
      : "text-muted-foreground hover:bg-accent/40 hover:text-foreground";

  return (
    <div
      role="tablist"
      aria-label={t("Projects")}
      className="flex items-end gap-px overflow-x-auto px-1"
    >
      <div
        {...tabProps(ALL)}
        data-slot="all-projects"
        className={`flex shrink-0 cursor-pointer items-center rounded-t-lg px-3 py-1.5 text-xs transition-all outline-none focus-visible:ring-2 focus-visible:ring-ring ${look(ALL)}`}
      >
        All projects
      </div>
      {tabs.map((tab) => (
        <div
          key={tab.id}
          {...tabProps(tab.id)}
          className={`group flex min-w-[160px] max-w-[240px] cursor-pointer items-center justify-between gap-1.5 rounded-t-lg px-3 py-1.5 text-xs transition-all outline-none focus-visible:ring-2 focus-visible:ring-ring ${look(tab.id)}`}
        >
          {editingID === tab.id ? (
            <input
              ref={inputRef}
              value={editValue}
              onChange={(e) => setEditValue(e.target.value)}
              onBlur={commitRename}
              onKeyDown={(e) => {
                if (e.key === "Enter") commitRename();
                if (e.key === "Escape") setEditingID(null);
              }}
              className="w-24 rounded bg-transparent px-0.5 text-xs outline-none ring-1 ring-ring"
              aria-label="Rename project"
            />
          ) : (
            <SimpleTooltip content={tab.path ? `${tab.name} · ${tab.path}` : tab.name}>
              <span onDoubleClick={() => startEditing(tab)} className="max-w-[140px] truncate">
                {tab.name}
              </span>
            </SimpleTooltip>
          )}
          <Button
            variant="ghost"
            size="icon-xs"
            onClick={(e: React.MouseEvent) => {
              e.stopPropagation();
              onClose(tab.id);
            }}
            className="h-4 w-4 opacity-0 group-hover:opacity-100 focus-visible:opacity-100"
            aria-label={t("Close {name}", { name: tab.name })}
          >
            <X size={10} />
          </Button>
        </div>
      ))}
    </div>
  );
}
