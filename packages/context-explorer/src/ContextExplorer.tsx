// The assembled explorer (Apache-2.0).
// The ladder and filter bar update one scope tuple shared by all three panes.
// This supports project and workspace queries through the same components.

import { useState } from "react";
import { cn } from "@neokapi/ui-primitives";
import { ContextSearchPanel } from "./ContextSearchPanel";
import { GovernsPane } from "./GovernsPane";
import { LadderBreadcrumbs } from "./LadderBreadcrumbs";
import { LivesPane } from "./LivesPane";
import { RelatesPane } from "./RelatesPane";
import { ScopeFilterBar } from "./ScopeFilterBar";
import { useScope } from "./ScopeProvider";
import type { TextLink } from "./textLink";
import type { RelationSubject } from "./types";

export interface ContextExplorerProps {
  /** Draws the link to a text in its document. */
  link: TextLink;
  /** Cap on each pane's list. */
  limit?: number;
  /** Rendered above the ladder — a surface's own title or toolbar. */
  header?: React.ReactNode;
  className?: string;
}

export function ContextExplorer({ link, limit, header, className }: ContextExplorerProps) {
  const { setDimension, setScope, scope } = useScope();
  const [subject, setSubject] = useState<RelationSubject | undefined>(undefined);

  return (
    <div className={cn("flex min-h-0 flex-col gap-4", className)} data-testid="context-explorer">
      {header}

      {/* Search first: it is what a reader comes to this page to do. The
          ladder and filters below it set the scope it searches. */}
      <ContextSearchPanel link={link} limit={limit} onSelect={setSubject} />

      <div className="space-y-3">
        <LadderBreadcrumbs />
        <ScopeFilterBar />
      </div>

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
        <GovernsPane limit={limit} />
        <LivesPane
          link={link}
          limit={limit}
          onOpenCollection={(collection) => setDimension("collection", collection)}
        />
        <RelatesPane
          subject={subject}
          link={link}
          limit={limit}
          onScopeTo={(at) =>
            setScope({
              ...scope,
              project: at.project_id ?? scope.project,
              collection: at.collection ?? scope.collection,
              path: at.document,
            })
          }
        />
      </div>
    </div>
  );
}
