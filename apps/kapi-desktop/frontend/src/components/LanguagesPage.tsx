// Content → Languages: what is left to do in the target languages, what a run
// would do, and the run.
//
// A project whose recipe declares no target language has no standing to show.
// The page then offers the languages section of Settings in place, so the first
// language is added here without leaving the page.

import { PageContainer, PageHeader } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { KapiProject } from "../types/api";
import { ConvergenceHero, type ConvergenceHeroProps } from "./ConvergenceHero";
import { LanguagesSection } from "./ProjectSettingsPage";

export interface LanguagesPageProps extends Omit<ConvergenceHeroProps, "onOpen"> {
  project: KapiProject;
  /** Whether the saved recipe declares a target language. */
  hasTargetLanguages: boolean;
  onUpdate: (project: KapiProject) => void;
}

export function LanguagesPage({
  project,
  hasTargetLanguages,
  onUpdate,
  ...standing
}: LanguagesPageProps) {
  if (!hasTargetLanguages) {
    return (
      <PageContainer width="narrow" data-slot="languages-setup">
        <PageHeader
          help="languages"
          title={t("Languages")}
          subtitle={t(
            "Add a language to translate into. The page then shows what is left to translate, and the translations wait in Review.",
          )}
        />
        <LanguagesSection project={project} onUpdate={onUpdate} untitled />
      </PageContainer>
    );
  }
  return (
    <PageContainer width="wide" data-slot="languages-page">
      <PageHeader help="languages" title={t("Languages")} />
      <div data-slot="language-standing">
        <ConvergenceHero {...standing} />
      </div>
    </PageContainer>
  );
}
