// Review of a project no folder on this machine carries. A question counts uses
// in the project's files, so this page reads the digest instead: the same
// suggestions, as a list beside a detail pane, with nothing to answer.

import { PageHeader } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { ContextDigestPanel } from "./ContextDigestPanel";
import { PageCommand } from "./PlaceFrame";

export interface ReviewDigestPageProps {
  tabID: string;
  /** The suggestion to open on, by its key in the list (`suggested:<id>`, `conflict:<id>`). */
  row?: string;
  onNavigate: (view: string) => void;
}

export function ReviewDigestPage({ tabID, row, onNavigate }: ReviewDigestPageProps) {
  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader
        help="decide"
        className="mb-0 shrink-0 px-6 pt-5 pb-3"
        title={t("Review")}
        actions={<PageCommand command="kapi context review" />}
      />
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
