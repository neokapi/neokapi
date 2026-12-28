// A followed project's review plan on the Review tab: the step the team is
// on, one button that opens it, the steps that only wait and why, the later
// steps as a short list, and one line per language whose translations wait
// for the context. The server decides every state and count and which step
// is next (the inbox's plan in brief); this card shows them.
import {
  nextPlanStep,
  type PlanLevel,
  type PlanStep,
  type PlanWait,
  type ReviewInboxProject,
} from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { memo } from "react";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { languageLabel, listOf } from "../../lib/feed";
import {
  contextOpenFact,
  contextPlacesAction,
  planStepLabel,
  planStepTitle,
} from "../../lib/labels";
import { Monogram } from "./Monogram";

/**
 * What the context's term scan is doing while the level has not started.
 * The server starts the scan when content arrives; this names the scan's state
 * or what it waits for.
 */
export function contextScanFact(
  scan: PlanStep["scan"],
  language: string,
  opts: { progress?: number; quotaResetsAt?: string } = {},
): string {
  switch (scan) {
    case "queued":
    case "processing":
      return opts.progress
        ? t("Reading your content, {progress}% done", { progress: opts.progress })
        : t("Reading your content");
    case "failed":
      return t("Reading your content failed. The next push tries again.");
    case "waiting_quota":
      return opts.quotaResetsAt
        ? t("Waits for the AI limit to reset on {date}", {
            date: resetDate(opts.quotaResetsAt, language),
          })
        : t("Waits for the AI limit to reset");
    case "waiting_credits":
      return t("Waits for AI credits: this workspace has none left");
    case "read_only":
      return t("Waits for a subscription: this workspace is read-only");
    case "no_ai":
      return t("Waits for an AI provider: this server has none set up");
    case "waiting_push":
      return t("Starts with the next push");
    default:
      return t("Starts when content arrives");
  }
}

/**
 * What the job proposing target terms is doing, or what it waits for, or
 * null when no job runs and nothing holds one back. The server starts the job
 * when a term scan completes, a target language is added or a push lands.
 */
export function contextProposalsFact(
  proposals: PlanStep["proposals"],
  language: string,
  quotaResetsAt?: string,
): string | null {
  switch (proposals) {
    case "queued":
    case "processing":
      return t("Proposing terms in your target languages");
    case "waiting_quota":
      return quotaResetsAt
        ? t("Term proposals wait for the AI limit to reset on {date}", {
            date: resetDate(quotaResetsAt, language),
          })
        : t("Term proposals wait for the AI limit to reset");
    case "waiting_credits":
      return t("Term proposals wait for AI credits: this workspace has none left");
    case "read_only":
      return t("Term proposals wait for a subscription: this workspace is read-only");
    case "no_ai":
      return t("Term proposals wait for an AI provider: this server has none set up");
    default:
      return null;
  }
}

/** The AI limit's reset day in the reader's language. The limit resets at midnight UTC. */
function resetDate(iso: string, language: string): string {
  const when = new Date(iso);
  if (Number.isNaN(when.getTime())) return iso;
  return new Intl.DateTimeFormat(language, { dateStyle: "long", timeZone: "UTC" }).format(when);
}

/**
 * The step's one fact for the Next card. The context step counts the project's
 * `suggestions` with the missing terms, so its fact needs them to tell the two apart.
 */
export function stepFact(step: PlanStep, language: string, suggestions: number): string {
  switch (step.state) {
    case "done":
      return t("Done");
    case "attention":
      return t(
        "{count, plural, one {{count, number} change since the last confirmation} other {{count, number} changes since the last confirmation}}",
        { count: step.changed },
      );
    case "not_started":
      if (step.level === "context") {
        return contextScanFact(step.scan, language, { quotaResetsAt: step.quotaResetsAt });
      }
      return t("Not started");
  }
  switch (step.level) {
    case "coordinates":
      return t("Not confirmed yet");
    case "policy":
      return step.settle === "held"
        ? t("Waits for the context")
        : t(
            "{count, plural, one {{count, number} translation clears every check} other {{count, number} translations clear every check}}",
            { count: step.count },
          );
    case "context":
      // The Next card is the person's step: their own count, which an
      // older cached step does not have.
      return contextOpenFact(suggestions, (step.mine ?? step.count) - suggestions);
    case "exceptions":
      return t(
        "{count, plural, one {{count, number} to review} other {{count, number} to review}}",
        { count: step.count },
      );
    case "interfaces":
      return t(
        "{count, plural, one {{count, number} page to read} other {{count, number} pages to read}}",
        { count: step.count },
      );
    default:
      return t("{count, number}", { count: step.count });
  }
}

/** What one step that only waits is waiting for. */
export function waitFact(w: PlanWait, language: string): string {
  if (w.reason === "other_languages") {
    const names = (w.locales ?? []).map((l) => languageLabel(l, language));
    return names.length > 0
      ? t("Terms missing in {languages}, reviewed by others", {
          languages: listOf(names, language),
        })
      : t("Terms missing in languages reviewed by others");
  }
  return contextScanFact(w.reason, language, { quotaResetsAt: w.quotaResetsAt });
}

/** The step's one count or state word for the list of later steps. */
export function stepValue(step: PlanStep): string {
  switch (step.state) {
    case "done":
      return t("Done");
    case "not_started":
      return t("Not started");
    case "attention":
      return t("{count, plural, one {{count, number} change} other {{count, number} changes}}", {
        count: step.changed,
      });
  }
  if (step.level === "coordinates") return t("To confirm");
  if (step.level === "policy" && step.settle === "held") return t("Waits");
  // Terms are missing only in languages other people review.
  if (step.level === "context" && step.mine === 0) return t("Waits");
  return t("{count, number}", { count: step.mine ?? step.count });
}

/**
 * The steps the server skipped for the next one because they only wait: one
 * row per step, its name and what it waits for. Home and the Review tab show
 * it beside the next step.
 */
export function PlanWaitingNote({ waiting, testID }: { waiting: PlanWait[]; testID: string }) {
  if (!waiting?.length) return null;
  return (
    <View testID={testID} className="gap-1">
      {waiting.map((w) => (
        <View
          key={w.level}
          testID={`${testID}-${w.level}`}
          accessible
          className="flex-row items-start gap-2"
        >
          <Text className="text-muted-foreground text-sm font-semibold">
            {planStepLabel(w.level)}
          </Text>
          <Text className="text-muted-foreground flex-1 text-sm">
            {waitFact(w, activeLocale())}
          </Text>
        </View>
      ))}
    </View>
  );
}

/** One later step: its name and one count or state word. */
function StepRow({
  step,
  onPress,
  testID,
}: {
  step: PlanStep;
  onPress: () => void;
  testID: string;
}) {
  const name = planStepLabel(step.level);
  const value = stepValue(step);
  const muted = step.state === "done" || step.state === "not_started";
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={t("{step}, {value}", { step: name, value })}
      onPress={onPress}
      className="flex-row items-center py-1.5 active:opacity-70"
    >
      <Text className="text-foreground flex-1 text-[15px]">{name}</Text>
      <Text
        className={`text-[15px] tabular-nums ${
          step.state === "attention"
            ? "text-warning font-semibold"
            : muted
              ? "text-muted-foreground"
              : "text-foreground font-semibold"
        }`}
      >
        {value}
      </Text>
    </Pressable>
  );
}

/**
 * A followed project's plan: its name and the step it is on, the Next card,
 * the later steps, the held translations, and, before the person has chosen
 * their languages, the button that opens the setup.
 */
export const PlanCard = memo(function PlanCard({
  project,
  suggestions,
  showWorkspace,
  onStep,
  onSetup,
}: {
  project: ReviewInboxProject;
  /** The project's suggestions waiting for the person. */
  suggestions: number;
  showWorkspace: boolean;
  onStep: (p: ReviewInboxProject, level: PlanLevel) => void;
  onSetup: (p: ReviewInboxProject) => void;
}) {
  const [primaryForeground] = useCSSVariable(["--color-primary-foreground"]);
  const plan = project.plan;
  const next = plan ? nextPlanStep(plan.steps, plan.next) : undefined;
  const index = next && plan ? plan.steps.indexOf(next) : -1;
  const later = plan ? (next ? plan.steps.slice(index + 1) : plan.steps) : [];
  return (
    <View
      testID={`plan-card-${project.project}`}
      className="bg-card border-border mx-4 mb-3 gap-3 rounded-3xl border p-4"
    >
      <View className="flex-row items-center gap-3">
        <Monogram name={project.projectName} seed={project.project} size={32} />
        <View className="flex-1">
          <Text numberOfLines={1} className="text-foreground text-[17px] font-semibold">
            {project.projectName}
          </Text>
          {showWorkspace ? (
            <Text numberOfLines={1} className="text-muted-foreground text-xs">
              {project.workspaceName}
            </Text>
          ) : null}
        </View>
        {plan ? (
          <Text
            testID={`plan-card-${project.project}-position`}
            className="text-muted-foreground text-xs"
          >
            {next
              ? t("Step {n} of {total}", { n: index + 1, total: plan.steps.length })
              : (plan.waiting?.length ?? 0) > 0
                ? t("Waits")
                : t("Every step is done")}
          </Text>
        ) : null}
      </View>

      {!plan ? (
        <Text className="text-muted-foreground text-sm">
          Nothing waits in the languages you follow
        </Text>
      ) : null}

      {next ? (
        <View className="bg-primary/10 border-primary gap-1 rounded-2xl border p-3.5">
          <Text className="text-primary text-xs font-semibold uppercase">Next</Text>
          <Text className="text-foreground text-[17px] font-semibold">
            {planStepTitle(next.level)}
          </Text>
          <Text
            testID={`plan-card-${project.project}-fact`}
            className="text-muted-foreground text-sm"
          >
            {stepFact(next, activeLocale(), suggestions)}
          </Text>
          <Pressable
            testID={`plan-card-${project.project}-next`}
            accessibilityRole="button"
            onPress={() => onStep(project, next.level)}
            className="bg-primary mt-2 flex-row items-center justify-center gap-1 rounded-xl py-2.5 active:opacity-80"
          >
            <Text className="text-primary-foreground shrink text-center text-sm font-semibold">
              {next.level === "coordinates"
                ? contextPlacesAction(next.state === "attention")
                : t("Open")}
            </Text>
            <Ionicons name="chevron-forward" size={14} color={String(primaryForeground)} />
          </Pressable>
        </View>
      ) : null}

      {plan ? (
        <PlanWaitingNote
          testID={`plan-card-${project.project}-waiting`}
          waiting={plan.waiting ?? []}
        />
      ) : null}

      {later.length > 0 ? (
        <View>
          {later.map((s) => (
            <StepRow
              key={s.level}
              testID={`plan-card-${project.project}-${s.level}`}
              step={s}
              onPress={() => onStep(project, s.level)}
            />
          ))}
        </View>
      ) : null}

      {plan?.held.map((h) => (
        <Text
          key={h.locale}
          testID={`plan-card-${project.project}-held-${h.locale}`}
          className="text-muted-foreground text-sm"
        >
          {t(
            "{count, plural, one {{count, number} {language} translation waits until the context is decided.} other {{count, number} {language} translations wait until the context is decided.}}",
            { count: h.count, language: languageLabel(h.locale, activeLocale()) },
          )}
        </Text>
      ))}

      {!project.saved ? (
        <Pressable
          testID={`plan-card-${project.project}-setup`}
          accessibilityRole="button"
          onPress={() => onSetup(project)}
          className="bg-primary items-center rounded-xl py-2.5 active:opacity-80"
        >
          <Text className="text-primary-foreground text-sm font-semibold">
            Choose your languages
          </Text>
        </Pressable>
      ) : null}
    </View>
  );
});
