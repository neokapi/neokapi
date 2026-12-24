// Review → Suggestions: one question per suggestion that waits for a person,
// as `kapi rules` asks it. A question counts uses in the project's files, so a
// project with no folder on this machine reads the digest instead: the same
// suggestions, as a list beside a detail pane, with nothing to answer.

import { PageHeader } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { OpenDocument } from "../lib/screenTargets";
import { ContextDigestPanel } from "./ContextDigestPanel";
import { DecidePage } from "./DecidePage";

export interface SuggestionsPageProps {
  tabID: string;
  /** The suggestion to open on, by its key in the list (`suggested:<id>`, `conflict:<id>`). */
  row?: string;
  /** No folder on this machine carries the project. */
  contextOnly?: boolean;
  onNavigate: (view: string) => void;
  onOpenDocument?: OpenDocument;
}

export function SuggestionsPage({
  tabID,
  row,
  contextOnly,
  onNavigate,
  onOpenDocument,
}: SuggestionsPageProps) {
  if (!contextOnly) {
    return (
      <DecidePage
        tabID={tabID}
        defaultSelected={row}
        onOpenDocument={onOpenDocument}
        onOpenOverview={() => onNavigate("home:overview")}
      />
    );
  }
  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader help="decide" className="mb-0 shrink-0 px-6 pt-5 pb-3" title={t("Suggestions")} />
      <div className="min-h-0 flex-1 border-t border-border">
        <ContextDigestPanel
          tabID={tabID}
          defaultSelected={row}
          canDecide={false}
          onConnectAssistant={() => onNavigate("settings:assistants")}
        />
      </div>
    </div>
  );
}
