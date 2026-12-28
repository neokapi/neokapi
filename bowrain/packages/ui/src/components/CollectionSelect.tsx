// Picks the collection a list of documents shows. The collections stand in
// groups, by where they sit in the project: a recipe that declares
// `channel: bowrain/app` puts a collection under "bowrain" as "app".

import { useMemo, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import {
  Button,
  ChangeButton,
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
  DropdownMenu,
  DropdownMenuContent,
  ChangeMenuItem,
  DropdownMenuTrigger,
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@neokapi/ui-primitives";
import type { CollectionInfo, ProjectInfo } from "../types/api";
import { defaultGroupingAxis, groupCollectionsByAxis } from "./collectionGrouping";
import { ChevronsUpDown, Layers, MoreHorizontal, Pencil, Plug, Plus, Trash2 } from "./icons";

export interface CollectionSelectProps {
  collections: CollectionInfo[];
  /** The id of the picked collection, "" for the documents in none, and undefined for all of them. */
  value: string | undefined;
  onChange: (collection: string | undefined) => void;
  /** The acts on a collection. Absent where the person may not manage files. */
  onCreate?: () => void;
  onEdit?: (collection: CollectionInfo) => void;
  onDelete?: (collection: CollectionInfo) => void;
}

/** Whether a person can add, change and delete what a collection holds. */
export function isEditableCollection(c: CollectionInfo): boolean {
  return c.editable ?? c.kind === "uploaded";
}

/**
 * Whether a person uploaded a document, so that the project holds no other copy
 * of it: collection is the id of the one it is in, empty for none.
 */
export function isUploadedDocument(project: ProjectInfo, collection: string | undefined): boolean {
  const holds = project.collections?.find((c) => c.id === collection);
  return project.editable !== false && (!holds || isEditableCollection(holds));
}

/** What a collection is called inside its group: the coordinate the group's name does not say. */
function nameInGroup(c: CollectionInfo, axis?: string): string {
  const rest = Object.entries(c.coordinates ?? {}).filter(([a]) => a !== axis);
  return rest.length === 1 ? rest[0][1] : c.name;
}

export function CollectionSelect({
  collections,
  value,
  onChange,
  onCreate,
  onEdit,
  onDelete,
}: CollectionSelectProps) {
  const [open, setOpen] = useState(false);
  const { named, rest, axis, groups } = useMemo(() => {
    const named = collections.filter((c) => !c.is_default);
    const axis = defaultGroupingAxis(named);
    return {
      named,
      rest: collections.find((c) => c.is_default),
      axis,
      groups: groupCollectionsByAxis(named, axis),
    };
  }, [collections]);
  // One collection and no way to add another is not a choice.
  if (named.length === 0 && !onCreate) return null;

  const picked = named.find((c) => c.id === value);
  const pick = (id: string | undefined) => {
    onChange(id);
    setOpen(false);
  };
  const count = (n: number) => (
    <span className="ml-auto pl-3 text-muted-foreground tabular-nums">
      {t("{count, number}", "how many documents a collection has", { count: n })}
    </span>
  );
  const editable = picked && isEditableCollection(picked);
  return (
    <span className="inline-flex max-w-full items-center gap-1">
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <Button
            variant="outline"
            size="sm"
            role="combobox"
            aria-expanded={open}
            aria-label={t("Collection")}
            data-slot="documents-collection"
            className="max-w-60 font-normal"
          >
            <Layers className="shrink-0 text-muted-foreground" aria-hidden />
            {picked ? (
              <span translate="no" className="truncate">
                {picked.name}
              </span>
            ) : (
              <span className="truncate">
                {value === undefined ? t("All collections") : t("No collection")}
              </span>
            )}
            <ChevronsUpDown className="size-3 shrink-0 opacity-50" aria-hidden />
          </Button>
        </PopoverTrigger>
        <PopoverContent className="min-w-64 p-0" align="start">
          <Command
            // An id names each collection, and nobody searches for one.
            filter={(_, typed, names) =>
              names?.join(" ").toLowerCase().includes(typed.trim().toLowerCase()) ? 1 : 0
            }
          >
            <CommandInput placeholder={t("Search collections")} />
            <CommandList>
              <CommandEmpty>{t("Nothing found")}</CommandEmpty>
              <CommandGroup>
                <CommandItem
                  value="*"
                  keywords={[t("All collections")]}
                  data-checked={value === undefined}
                  onSelect={() => pick(undefined)}
                >
                  {t("All collections")}
                </CommandItem>
              </CommandGroup>
              {groups.map((g) => (
                <CommandGroup
                  key={g.value}
                  heading={g.value ? <span translate="no">{g.value}</span> : undefined}
                >
                  {g.collections.map((c) => (
                    <CommandItem
                      key={c.id}
                      value={c.id}
                      keywords={[c.name, g.value]}
                      title={c.name}
                      data-checked={c.id === value}
                      data-collection={c.name}
                      onSelect={() => pick(c.id)}
                    >
                      <span translate="no" className="truncate">
                        {nameInGroup(c, axis)}
                      </span>
                      {c.kind === "connected" && (
                        <Plug className="size-3 shrink-0" aria-label={t("Connected")} />
                      )}
                      {count(c.item_count)}
                    </CommandItem>
                  ))}
                </CommandGroup>
              ))}
              {rest && rest.item_count > 0 && named.length > 0 && (
                <CommandGroup>
                  <CommandItem
                    value="-"
                    keywords={[t("No collection")]}
                    data-checked={value === ""}
                    onSelect={() => pick("")}
                  >
                    {t("No collection")}
                    {count(rest.item_count)}
                  </CommandItem>
                </CommandGroup>
              )}
            </CommandList>
            {onCreate && (
              <>
                <CommandSeparator />
                <ChangeButton
                  variant="ghost"
                  size="sm"
                  className="m-1 justify-start"
                  data-slot="collection-create"
                  onClick={() => {
                    setOpen(false);
                    onCreate();
                  }}
                >
                  <Plus aria-hidden />
                  {t("New collection")}
                </ChangeButton>
              </>
            )}
          </Command>
        </PopoverContent>
      </Popover>
      {editable && (onEdit || onDelete) && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("Change the collection {name}", { name: picked.name })}
            >
              <MoreHorizontal aria-hidden />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            {onEdit && (
              <ChangeMenuItem onClick={() => onEdit(picked)}>
                <Pencil aria-hidden />
                {t("Edit")}
              </ChangeMenuItem>
            )}
            {onDelete && (
              <ChangeMenuItem variant="destructive" onClick={() => onDelete(picked)}>
                <Trash2 aria-hidden />
                {t("Delete")}
              </ChangeMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </span>
  );
}
