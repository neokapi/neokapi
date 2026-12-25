// The ports the Bowrain preview draws the project screens through. Each
// reads and never acts: it carries the reads and no decide, assign, fix
// or check, so the screens draw no control that changes the project.
//
// The local port reads the tab's own project on this Mac. The remote port
// reads the server the recipe's `server:` block connects to, through the
// sign-in on this Mac; the Share page picks it when the recipe names a
// server and a sign-in names that server.

import { useMemo } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { ContextActor, ProjectScreensPort, ScreenTarget } from "@neokapi/project-screens";
import { api } from "../hooks/useApi";
import { passageOf } from "./passages";
import type { PreviewRefusal, ShareView, VenuePreviewAnswer, VenuePreviewPart } from "../types/api";

/** A read that answers null, with no backend behind it, rejects instead. */
export async function required<T>(read: Promise<T | null>): Promise<T> {
  const value = await read;
  if (value === null) throw new Error(t("This project could not be read from the desktop"));
  return value;
}

/**
 * A read-only port over the tab's own project, read through the bindings the
 * tab's own pages read through.
 */
export function localPreviewPort(tabID: string): ProjectScreensPort {
  return {
    overviewSummary: () => required(api.overviewSummary(tabID)),
    readerFile: (path) => required(api.readerFile(tabID, path)),
    decideView: () => required(api.rulesDecideView(tabID)),
    passage: async (request) => passageOf(await api.passage(tabID, JSON.stringify(request))),
    keptRules: () => required(api.keptRules(tabID)),
  };
}

/** Where a preview reads the project: the Bowrain server, or this Mac. */
export type PreviewSource = "venue" | "local";

/**
 * The source a Share page previews: the server when the recipe names one and
 * a sign-in on this Mac names it, this Mac otherwise.
 */
export function previewSource(view: ShareView | null | undefined): PreviewSource {
  return view?.sharing.venue_host && view.signed_in ? "venue" : "local";
}

/** A read the server, or this Mac, refused, carrying the refusal as it came. */
export class PreviewRefusalError extends Error {
  readonly refusal: PreviewRefusal;
  constructor(refusal: PreviewRefusal) {
    super(refusal.message ?? "");
    this.name = "PreviewRefusalError";
    this.refusal = refusal;
  }
}

/** One part of the project from the server, or the refusal as an error. */
async function fromVenue<K extends Exclude<keyof VenuePreviewAnswer, "refusal">>(
  tabID: string,
  part: VenuePreviewPart,
  key: K,
  item = "",
): Promise<NonNullable<VenuePreviewAnswer[K]>> {
  const answer = await api.venuePreview(tabID, part, item);
  if (answer?.refusal) throw new PreviewRefusalError(answer.refusal);
  const value = answer?.[key];
  if (value === undefined || value === null) {
    throw new Error(t("This project could not be read from Bowrain"));
  }
  return value as NonNullable<VenuePreviewAnswer[K]>;
}

/**
 * A read-only port over the tab's project as the Bowrain server shows it. The
 * server takes a document by its path. A person the server leaves unnamed is
 * the one signed in, shown by `signedInAs`.
 */
export function remotePreviewPort(tabID: string, signedInAs?: string): ProjectScreensPort {
  return {
    overviewSummary: () => fromVenue(tabID, "overview", "overview"),
    readerFile: (path) => fromVenue(tabID, "reader", "reader", path),
    decideView: () => fromVenue(tabID, "decide", "decide"),
    passage: async (request) =>
      passageOf(await fromVenue(tabID, "passage", "passage", JSON.stringify(request))),
    keptRules: () => fromVenue(tabID, "kept", "kept"),
    actorName: (actor: ContextActor) =>
      actor.name || (actor.kind === "person" && signedInAs ? signedInAs : undefined),
  };
}

/**
 * The port a Share page previews through and where it reads: the remote port
 * when `previewSource` picks the server, the local port otherwise. The same
 * object while the tab, the source and the signed-in name are.
 */
export function usePreviewPort(
  tabID: string,
  view: ShareView | null | undefined,
): { port: ProjectScreensPort; source: PreviewSource } {
  const source = previewSource(view);
  const signedInAs = view?.signed_in_as;
  const port = useMemo(
    () => (source === "venue" ? remotePreviewPort(tabID, signedInAs) : localPreviewPort(tabID)),
    [tabID, source, signedInAs],
  );
  return { port, source };
}

/** The targets a preview opens: Home, a document and the Rules tab. */
export function previewOpens(target: ScreenTarget): boolean {
  switch (target.kind) {
    case "overview":
    case "reader":
    case "rules":
    case "kept":
      return true;
    default:
      return false;
  }
}
