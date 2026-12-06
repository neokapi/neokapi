// Pin a node into one of the project's pinned collections (Apache-2.0). The
// button opens a list of the collections, each checked when it holds the node,
// and a field that starts a new collection with the node in it. Collections
// are the team's, so every member sees the same list.

import { useState } from "react";
import {
  Button,
  Checkbox,
  Input,
  Popover,
  PopoverContent,
  PopoverTrigger,
  cn,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { Pin } from "lucide-react";
import type { PinnedCollection } from "../pinned";
import { holdsNode } from "../pinned";
import type { RelationSubject } from "../types";

export interface PinMenuProps {
  /** The node to pin. */
  target: Pick<RelationSubject, "kind" | "id">;
  /** The project's collections; undefined while they load. */
  collections: PinnedCollection[] | undefined;
  /** Pin the node into a collection. */
  onPin: (collectionId: string) => Promise<unknown>;
  /** Unpin the node from a collection. */
  onUnpin: (collectionId: string) => Promise<unknown>;
  /** Start a collection named `name` that holds the node. */
  onCreate: (name: string) => Promise<unknown>;
  /** Draw the button as an icon only, for a row. */
  compact?: boolean;
  className?: string;
}

export function PinMenu({
  target,
  collections,
  onPin,
  onUnpin,
  onCreate,
  compact,
  className,
}: PinMenuProps) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState<string | undefined>(undefined);
  const [failed, setFailed] = useState<string | undefined>(undefined);
  const pinnedIn = (collections ?? []).filter((c) => holdsNode(c, target)).length;

  const run = async (key: string, action: () => Promise<unknown>) => {
    setBusy(key);
    setFailed(undefined);
    try {
      await action();
    } catch (err) {
      setFailed(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(undefined);
    }
  };

  const create = () => {
    const trimmed = name.trim();
    if (!trimmed) return;
    void run("new", async () => {
      await onCreate(trimmed);
      setName("");
    });
  };

  const label = pinnedIn > 0 ? t("Pinned") : t("Pin");

  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          variant="outline"
          size={compact ? "icon-sm" : "sm"}
          className={cn(compact ? "" : "gap-1.5", className)}
          aria-label={compact ? label : undefined}
          data-testid="pin-menu"
          data-pinned={pinnedIn > 0 || undefined}
        >
          <Pin
            className={cn("size-3.5", pinnedIn > 0 && "fill-current text-primary")}
            aria-hidden
            data-icon="inline-start"
          />
          {!compact && label}
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-64">
        <p className="text-xs font-medium text-muted-foreground">{t("Pin to a collection")}</p>
        {collections === undefined ? (
          <p className="text-xs text-muted-foreground">{t("Loading collections…")}</p>
        ) : collections.length === 0 ? (
          <p className="text-xs text-muted-foreground">{t("No collections yet.")}</p>
        ) : (
          <ul className="-mx-1 flex max-h-56 flex-col overflow-y-auto">
            {collections.map((c) => {
              const held = holdsNode(c, target);
              const id = `pin-${c.id}`;
              return (
                <li key={c.id}>
                  <label
                    htmlFor={id}
                    className="flex cursor-pointer items-center gap-2 rounded-md px-1.5 py-1.5 text-sm hover:bg-muted"
                  >
                    <Checkbox
                      id={id}
                      aria-label={c.name}
                      checked={held}
                      disabled={busy !== undefined}
                      onCheckedChange={() =>
                        void run(c.id, () => (held ? onUnpin(c.id) : onPin(c.id)))
                      }
                    />
                    <span className="min-w-0 flex-1 truncate">{c.name}</span>
                    <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                      {c.items.length}
                    </span>
                  </label>
                </li>
              );
            })}
          </ul>
        )}
        <form
          className="flex items-center gap-1.5 border-t pt-2.5"
          onSubmit={(e) => {
            e.preventDefault();
            create();
          }}
        >
          <Input
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("New collection")}
            aria-label={t("New collection name")}
            className="h-7 text-xs"
          />
          <Button type="submit" size="sm" disabled={!name.trim() || busy !== undefined}>
            {t("Create")}
          </Button>
        </form>
        {failed && <p className="text-[11px] text-destructive">{failed}</p>}
      </PopoverContent>
    </Popover>
  );
}
