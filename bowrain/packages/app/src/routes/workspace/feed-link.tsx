// Where the feed leads: an entry to what it is about, a text to its place in
// its document, a language to the documents in it, and a number of what a
// decision led to, to the texts it counts.

import { useCallback } from "react";
import { Link } from "@tanstack/react-router";
import type { FeedLinkTo } from "@neokapi/ui";
import { passagePage } from "../../passage-link";
import { inProject } from "../project-scope";
import { changeAddress } from "./review-address";

/** The kinds whose entry has a page of its own, which lists everything it touched. */
const TOUCHES: ReadonlySet<string> = new Set(["push", "review_summary", "context_change"]);

/** Draws the links of the feed. `picked` is the project the place shows, if one is. */
export function useFeedLink(ws: string, picked?: string): FeedLinkTo {
  return useCallback<FeedLinkTo>(
    ({ entry, text, locale, show }, props) => {
      const projectId = entry.project?.id;
      const stream = entry.stream || entry.link.stream || "main";
      const params = { workspace: ws };
      if (show) {
        return (
          <Link
            to="/$workspace/activity/$entry/led-to"
            params={{ workspace: ws, entry: entry.id }}
            search={{ ...inProject(picked), show }}
            {...props}
          />
        );
      }
      if (!projectId) {
        // What the workspace shares belongs to no project: its terms, or a change to them.
        const search = inProject(picked, stream);
        if (entry.kind === "change_set" && entry.link.id) {
          return (
            <Link
              to="/$workspace/review"
              params={params}
              search={{ ...search, item: changeAddress(entry.link.id) }}
              {...props}
            />
          );
        }
        return entry.kind === "context_change" ? (
          <Link to="/$workspace/context/terms" params={params} search={search} {...props} />
        ) : null;
      }
      if (text) {
        return <Link {...passagePage({ ws, projectId, stream }, text.place)} {...props} />;
      }
      const search = inProject(projectId, stream);
      if (locale) {
        return (
          <Link
            to="/$workspace/content"
            params={params}
            search={{ ...search, locale }}
            {...props}
          />
        );
      }
      if (TOUCHES.has(entry.kind)) {
        return (
          <Link
            to="/$workspace/activity/$entry"
            params={{ workspace: ws, entry: entry.id }}
            search={search}
            {...props}
          />
        );
      }
      switch (entry.kind) {
        case "convergence_activity":
          return entry.link.id ? (
            <Link
              to="/$workspace/runs/$run"
              params={{ workspace: ws, run: entry.link.id }}
              search={search}
              {...props}
            />
          ) : null;
        case "change_set":
          return entry.link.id ? (
            <Link
              to="/$workspace/review"
              params={params}
              search={{ ...search, item: changeAddress(entry.link.id) }}
              {...props}
            />
          ) : null;
        case "recipe_change":
          return <Link to="/$workspace/settings" params={params} search={search} {...props} />;
        default:
          return null;
      }
    },
    [ws, picked],
  );
}
