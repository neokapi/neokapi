import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@neokapi/ui-primitives";
import { useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { ProjectInfo } from "../types/api";
import { ChevronDown, FolderOpen } from "./icons";

export interface ProjectPickerProps {
  /** Absent while they are read. */
  projects?: Pick<ProjectInfo, "id" | "name">[];
  /** The picked project. Absent means all projects. */
  projectId?: string;
  /** Called with the project picked, or undefined for all projects. */
  onPick: (projectId: string | undefined) => void;
}

/** Matches a row by the project's name, wherever the typed text sits in it. */
const byName = (value: string, search: string, keywords?: string[]) =>
  (keywords?.[0] ?? value).toLowerCase().includes(search.trim().toLowerCase()) ? 1 : 0;

/**
 * The project the app shows, or all of them. It sits in the top bar and every
 * place follows it.
 */
export function ProjectPicker({ projects, projectId, onPick }: ProjectPickerProps) {
  const [open, setOpen] = useState(false);
  const all = t("All projects");
  // A project the list does not hold is named by its id, so the picker never
  // says "All projects" while the page shows one.
  const nameOf = (id: string) => (projects ? (projects.find((p) => p.id === id)?.name ?? id) : "…");
  const current = projectId ? nameOf(projectId) : all;

  const pick = (id: string | undefined) => {
    setOpen(false);
    if (id !== projectId) onPick(id);
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="project-picker"
          aria-label={t("Project: {name}", { name: current })}
          className="inline-flex shrink-0 cursor-pointer items-center gap-1.5 rounded-md border border-border bg-transparent px-2.5 py-1 text-sm font-medium text-foreground transition-colors outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
        >
          <FolderOpen className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span translate="no" className="max-w-[18vw] truncate sm:max-w-[240px]">
            {current}
          </span>
          <ChevronDown className="size-3 shrink-0 text-muted-foreground" aria-hidden />
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-[280px] p-0">
        <Command filter={byName}>
          <CommandInput placeholder={t("Find a project")} />
          <CommandList>
            <CommandEmpty>{t("No project has that name.")}</CommandEmpty>
            <CommandGroup>
              <CommandItem
                value={all}
                data-checked={!projectId}
                data-testid="pick-all-projects"
                onSelect={() => pick(undefined)}
              >
                {all}
              </CommandItem>
              {projects?.map((p) => (
                <CommandItem
                  key={p.id}
                  // Two projects can share a name, so the row's value is the id.
                  value={p.id}
                  keywords={[p.name]}
                  data-checked={p.id === projectId}
                  data-testid={`pick-project-${p.id}`}
                  onSelect={() => pick(p.id)}
                >
                  <span translate="no" className="truncate">
                    {p.name}
                  </span>
                </CommandItem>
              ))}
            </CommandGroup>
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  );
}
