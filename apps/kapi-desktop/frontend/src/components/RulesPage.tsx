// Context → Rules: the rules a person or an assistant put in force in the
// project, each with who kept it, when, and where it applies. A rule that came
// with the project's terms or its voice names nobody, so the page ends with the
// way to both.

import { useQuery } from "@tanstack/react-query";
import { KeptRulesView } from "@neokapi/project-screens";
import { Button, PageContainer, PageHeader } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { api } from "../hooks/useApi";
import { useInvalidateOnEvent } from "../hooks/useInvalidateOnEvent";
import { qk } from "../lib/queryKeys";

export interface RulesPageProps {
  tabID: string;
  /** Open a page of the project, by its address. */
  onNavigate: (view: string) => void;
}

export function RulesPage({ tabID, onNavigate }: RulesPageProps) {
  const key = qk.keptRules(tabID);
  const { data, error } = useQuery({
    queryKey: key,
    queryFn: () => api.keptRules(tabID),
    placeholderData: (previous) => previous,
  });
  useInvalidateOnEvent(["workspace:changed", "project-files-changed"], [key]);
  return (
    <PageContainer width="standard" data-slot="rules-page">
      <PageHeader help="rules" title={t("Rules")} />
      <KeptRulesView rules={data ?? null} error={error} />
      <div
        data-slot="other-rules"
        className="mt-4 flex flex-wrap items-center gap-2 text-xs text-muted-foreground"
      >
        <p>{t("The project's other rules come from its terms and its voice.")}</p>
        <Button size="xs" variant="outline" onClick={() => onNavigate("context:terms")}>
          {t("Terms")}
        </Button>
        <Button size="xs" variant="outline" onClick={() => onNavigate("context:voice")}>
          {t("Voice")}
        </Button>
      </div>
    </PageContainer>
  );
}
