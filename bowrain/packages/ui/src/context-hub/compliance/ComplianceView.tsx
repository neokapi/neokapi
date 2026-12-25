// How closely the content of a workspace keeps to its voices (AD-021): a row
// for each project with its latest score, then one project's score over time.
import { t } from "@neokapi/i18n-react/runtime";
import { ContextHub } from "../shell/ContextHub";
import { ComplianceOverview } from "./ComplianceOverview";
import { RollupMatrix } from "./RollupMatrix";

export interface ComplianceViewProps {
  /** The project picked for the page. Its score is shown. */
  projectId?: string;
  /** Opens a project's own page from the projects list. */
  onOpenProject?: (projectId: string) => void;
}

export function ComplianceView({ projectId, onOpenProject }: ComplianceViewProps) {
  return (
    <ContextHub
      title={t("Compliance")}
      description={t("How closely your content keeps to its voice.")}
    >
      <div data-slot="compliance" className="space-y-8">
        <RollupMatrix onOpenProject={onOpenProject} />
        <ComplianceOverview projectId={projectId} />
      </div>
    </ContextHub>
  );
}
