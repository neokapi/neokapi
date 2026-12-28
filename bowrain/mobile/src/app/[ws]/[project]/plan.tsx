// A project's review plan: five steps, one row each, ordered by the reach of
// each decision. Each row shows its state, its title and one fact; only the
// next step carries an action. The server decides every state and count
// (GET /:ws/:id/review/plan), including which translations the language decks
// hold until the context is decided. The involvement setting lives on
// the project's review languages screen. The policy step shows how the
// server settles after each run and its last pass; the phone has no settle
// button.
import {
  PLAN_LEVELS,
  planRuleLabel,
  type PlanLevel,
  type PlanRule,
  type PlanStep,
  type PlanStepState,
  type ReviewPlan,
} from "@neokapi/bowrain-client";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useRef, type ComponentRef, type ReactNode } from "react";
import { Pressable, RefreshControl, ScrollView, Text, View, type ViewProps } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { contextProposalsFact, contextScanFact, waitFact } from "../../../components/home/PlanCard";
import { QueryState } from "../../../components/List";
import { useAuth } from "../../../lib/auth";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { reviewPlanKey } from "../../../lib/plan";
import { ageLabel, languageLabel } from "../../../lib/feed";
import {
  contextOpenFact,
  contextPlacesAction,
  planStepLabel,
  termsMissingElsewhere,
} from "../../../lib/labels";
import { useReadState } from "../../../lib/readState";
import { readable } from "../../../lib/wide";

/**
 * The plan's step for a level. A server that sends no steps reads as the plan
 * named them: the next level open, the others done.
 */
function stepOf(p: ReviewPlan, level: PlanLevel): PlanStep {
  return (
    p.steps.find((s) => s.level === level) ?? {
      level,
      state: p.next === level ? "open" : "done",
      count: 0,
      progress: 0,
      done: p.next !== level,
      changed: 0,
    }
  );
}

/** The step's number, or a mark for its state. */
function Marker({ n, state, next }: { n: number; state: PlanStepState; next: boolean }) {
  const look = next
    ? "bg-primary"
    : state === "done"
      ? "bg-approve"
      : state === "attention"
        ? "bg-warning"
        : "bg-muted";
  const ink = next || state === "done" ? "text-primary-foreground" : "text-muted-foreground";
  return (
    <View className={`h-7 w-7 items-center justify-center rounded-full ${look}`}>
      <Text
        className={`text-sm font-semibold ${state === "attention" ? "text-warning-foreground" : ink}`}
      >
        {state === "done" && !next ? "✓" : state === "attention" ? "!" : n}
      </Text>
    </View>
  );
}

/** One step: its marker, title and one fact, and, on the next step, its action. */
function Row({
  n,
  level,
  state,
  next,
  title,
  fact,
  note,
  onLayout,
  children,
}: {
  n: number;
  level: PlanLevel;
  state: PlanStepState;
  next: boolean;
  title: string;
  fact: string;
  /** Shown on the step whether or not it is next. */
  note?: ReactNode;
  onLayout?: ViewProps["onLayout"];
  children?: ReactNode;
}) {
  return (
    <View
      onLayout={onLayout}
      testID={`plan-${level}`}
      className={`mx-4 mb-2 gap-2 rounded-2xl border px-4 py-3 ${
        next ? "border-primary bg-primary/10" : "border-border bg-card"
      }`}
    >
      <View className="flex-row items-center gap-3">
        <Marker n={n} state={state} next={next} />
        <View className="flex-1">
          <Text className="text-foreground text-base font-semibold">{title}</Text>
          <Text testID={`plan-${level}-fact`} className="text-muted-foreground text-sm">
            {fact}
          </Text>
        </View>
        {next ? (
          <Text
            testID={`plan-${level}-next`}
            className="text-primary text-xs font-semibold uppercase"
          >
            Next
          </Text>
        ) : null}
      </View>
      {note}
      {next ? children : null}
    </View>
  );
}

/** The next step's button. */
function Action({
  testID,
  label,
  onPress,
}: {
  testID: string;
  label: string;
  onPress: () => void;
}) {
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      onPress={onPress}
      className="bg-primary items-center rounded-xl py-2.5 active:opacity-80"
    >
      <Text className="text-primary-foreground text-center text-sm font-semibold">{label}</Text>
    </Pressable>
  );
}

/**
 * The rules behind the most findings in one place: the source, or a target
 * language. A rule with onOpen opens the deck narrowed to it.
 */
function RuleList({
  testID,
  title,
  rules,
  onOpen,
}: {
  testID: string;
  title: string;
  rules: PlanRule[];
  onOpen?: (r: PlanRule) => void;
}) {
  if (rules.length === 0) return null;
  return (
    <View testID={testID} className="gap-1">
      <Text className="text-muted-foreground text-xs font-semibold uppercase">{title}</Text>
      {rules.map((r) => (
        <Pressable
          key={r.key}
          testID={`${testID}-${r.key}`}
          accessibilityRole={onOpen ? "button" : undefined}
          disabled={!onOpen}
          onPress={onOpen ? () => onOpen(r) : undefined}
          className="flex-row items-baseline gap-2"
        >
          <Text
            numberOfLines={2}
            className={`flex-1 text-sm leading-5 ${onOpen ? "text-primary" : "text-foreground"}`}
          >
            {planRuleLabel(r)}
          </Text>
          <Text className="text-muted-foreground text-sm">
            {t("{count, plural, one {{count} finding} other {{count} findings}}", {
              count: r.count,
            })}
          </Text>
        </Pressable>
      ))}
    </View>
  );
}

export default function ReviewPlanScreen() {
  const { ws, project, step } = useLocalSearchParams<{
    ws: string;
    project: string;
    step?: string;
  }>();
  const scroll = useRef<ComponentRef<typeof ScrollView>>(null);
  const placed = useRef<string | undefined>(undefined);
  const { client } = useAuth();
  const qc = useQueryClient();
  const scope = { workspace: ws, project };
  const plan = useQuery({
    queryKey: reviewPlanKey(ws, project),
    queryFn: ({ signal }) => client.with({ signal }).reviewPlan(scope),
  });
  const pull = usePullRefresh(() => qc.invalidateQueries({ queryKey: reviewPlanKey(ws, project) }));

  useReadState(plan);
  if (!plan.data) {
    return (
      <View className="bg-background flex-1">
        <Stack.Screen options={{ title: t("Review plan") }} />
        <QueryState query={plan} shape="cards" size="screen" />
      </View>
    );
  }
  const p = plan.data;
  const lang = (l: string) => languageLabel(l, activeLocale());
  const failing = p.languages.reduce((n, l) => n + l.failing, 0);
  const pages = p.languages.reduce((n, l) => n + l.pages, 0);
  const pagesTotal = p.languages.reduce((n, l) => n + l.pagesTotal, 0);
  const settleable = p.languages.reduce((n, l) => n + l.settleable, 0);
  const openDeck = (locale: string | undefined, sample = false) =>
    locale
      ? router.push({
          pathname: "/[ws]/[project]/[locale]",
          params: sample ? { ws, project, locale, sample: "true" } : { ws, project, locale },
        })
      : undefined;
  const openRule = (locale: string, r: PlanRule) =>
    router.push({
      pathname: "/[ws]/[project]/[locale]",
      params: { ws, project, locale, rule: r.key, ruleName: planRuleLabel(r) },
    });
  const settleNow = p.policy.settle === "first_pass" || p.policy.settle === "policy";

  const fact = (s: PlanStep): string => {
    switch (s.level) {
      case "coordinates":
        if (s.state === "attention") {
          return t(
            "{count, plural, one {{count} change since the last confirmation} other {{count} changes since the last confirmation}}",
            { count: p.coordinates.changed },
          );
        }
        if (!p.coordinates.confirmed) return t("Not confirmed yet");
        return p.coordinates.confirmedByName
          ? t("Confirmed by {name}", { name: p.coordinates.confirmedByName })
          : t("Confirmed");
      case "context":
        if (s.state === "not_started") {
          return contextScanFact(s.scan, activeLocale(), {
            progress: p.context.scan?.progress,
            quotaResetsAt: s.quotaResetsAt ?? p.context.quotaResetsAt,
          });
        }
        if (s.state === "open") {
          // Open for the team with nothing for this person: the terms are
          // missing in languages other reviewers decide.
          const others = (p.waiting ?? []).find((w) => w.reason === "other_languages");
          if (others && s.mine === 0) return waitFact(others, activeLocale());
          return (
            contextOpenFact(p.context.waiting, (s.mine ?? s.count) - p.context.waiting) ||
            termsMissingElsewhere(s.count)
          );
        }
        return t(
          "{count, plural, one {{count} term in the source language} other {{count} terms in the source language}}",
          { count: p.context.concepts },
        );
      case "exceptions":
        if (s.state === "not_started")
          return t("Not started: the first check of the source starts it");
        if (failing > 0)
          return t(
            "{count, plural, one {{count} translation fails a check} other {{count} translations fail a check}}",
            { count: failing },
          );
        if ((p.exceptions.sourceFindings ?? 0) > 0) {
          return t(
            "{count, plural, one {{count} finding in the source} other {{count} findings in the source}}",
            { count: p.exceptions.sourceFindings ?? 0 },
          );
        }
        return t("Nothing fails a check");
      case "interfaces":
        if (pages === 0) return t("No pages to read");
        return p.involvement === "context"
          ? t(
              "{count, plural, one {Read {count, number} of {total, number} pages} other {Read {count, number} of {total, number} pages}}",
              { count: pages, total: pagesTotal },
            )
          : t(
              "{count, plural, one {{count} page with a translation waiting} other {{count} pages with a translation waiting}}",
              { count: pages },
            );
      case "policy":
        if (p.policy.settle === "none")
          return t("Every translation is read by a person, so the checks approve nothing.");
        if (p.policy.settle === "held") return t("Waits for the context");
        return settleable > 0
          ? t(
              "{count, plural, one {{count} translation clears every check} other {{count} translations clear every check}}",
              { count: settleable },
            )
          : t("Nothing left to approve");
    }
  };

  // The job proposing target terms: running, or what it waits for.
  const proposalsNote = (s: PlanStep): ReactNode => {
    const line = contextProposalsFact(
      s.proposals,
      activeLocale(),
      s.quotaResetsAt ?? p.context.quotaResetsAt,
    );
    if (!line) return null;
    return (
      <Text testID="plan-context-proposals" className="text-muted-foreground text-sm">
        {line}
      </Text>
    );
  };

  // The terms missing in other people's languages, beside the person's own part.
  const othersNote = (s: PlanStep): ReactNode => {
    const elsewhere = s.state === "open" && s.mine ? s.count - s.mine : 0;
    if (elsewhere <= 0) return null;
    return (
      <Text testID="plan-context-others" className="text-muted-foreground text-sm">
        {termsMissingElsewhere(elsewhere)}
      </Text>
    );
  };

  const contextNote = (s: PlanStep): ReactNode => {
    const others = othersNote(s);
    const proposals = proposalsNote(s);
    if (!others && !proposals) return null;
    return (
      <View className="gap-0.5 pl-10">
        {others}
        {proposals}
      </View>
    );
  };

  // How the server settles after each run, and the last pass. Under every
  // nothing settles, so the step says nothing more.
  const policyNote = (): ReactNode => {
    if (p.policy.settle === "none") return null;
    const auto = p.policy.auto;
    const last = p.policy.last;
    const name = auto?.byName ?? auto?.by ?? "";
    let autoLine: string | null = null;
    if (auto?.skip === "no_one")
      autoLine = t(
        "No translation is approved after a run until a manager sets the involvement or confirms where context applies",
      );
    else if (auto?.skip === "no_permission")
      autoLine = t(
        "No translation is approved after a run: {name} no longer has review access to this project",
        { name },
      );
    else if (auto && settleNow)
      autoLine = t("Approved after each run, credited to {name}", { name });
    if (!autoLine && !last) return null;
    return (
      <View testID="plan-policy-state" className="gap-0.5 pl-10">
        {autoLine ? (
          <Text testID="plan-policy-auto" className="text-muted-foreground text-sm">
            {autoLine}
          </Text>
        ) : null}
        {last ? (
          <Text testID="plan-policy-last" className="text-muted-foreground text-sm">
            {last.automatic
              ? t(
                  "{count, plural, one {Last pass after a run, {when}: {count} translation approved} other {Last pass after a run, {when}: {count} translations approved}}",
                  {
                    count: last.approved,
                    when: ageLabel(last.at, activeLocale()),
                  },
                )
              : t(
                  "{count, plural, one {Last pass by {name}, {when}: {count} translation approved} other {Last pass by {name}, {when}: {count} translations approved}}",
                  {
                    count: last.approved,
                    when: ageLabel(last.at, activeLocale()),
                    name: last.byName ?? last.by ?? "",
                  },
                )}
          </Text>
        ) : null}
      </View>
    );
  };

  const action = (level: PlanLevel): ReactNode => {
    switch (level) {
      case "coordinates":
        return (
          <Action
            testID="plan-coordinates-action"
            label={contextPlacesAction(stepOf(p, level).state === "attention")}
            onPress={() =>
              router.push({
                pathname: "/[ws]/[project]/coordinates",
                params: { ws, project, languages: p.languages.map((l) => l.locale).join(",") },
              })
            }
          />
        );
      case "context":
        if (p.context.waiting > 0) {
          return (
            <Action
              testID="plan-context-action"
              label="Review context"
              onPress={() =>
                router.push({ pathname: "/[ws]/[project]/context", params: { ws, project } })
              }
            />
          );
        }
        return null;
      case "exceptions":
        return (
          <>
            <RuleList
              testID="plan-rules-source"
              title="Source, by rule"
              rules={p.exceptions.byRule.source}
            />
            {p.languages.map((l) => (
              <RuleList
                key={l.locale}
                testID={`plan-rules-${l.locale}`}
                title={t("{language}, by rule", { language: lang(l.locale) })}
                rules={p.exceptions.byRule.targets[l.locale] ?? []}
                onOpen={(r) => openRule(l.locale, r)}
              />
            ))}
            {failing > 0 ? (
              <Action
                testID="plan-exceptions-action"
                label="Review the failing translations"
                onPress={() => openDeck(p.languages.find((l) => l.failing > 0)?.locale)}
              />
            ) : null}
          </>
        );
      case "interfaces":
        return pages > 0 ? (
          <Action
            testID="plan-interfaces-action"
            label="Read the pages"
            onPress={() =>
              openDeck(
                p.languages.find((l) => l.pages > 0)?.locale ?? p.languages[0]?.locale,
                p.involvement === "context",
              )
            }
          />
        ) : null;
      case "policy":
        return null;
    }
  };

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: t("Review plan") }} />
      <ScrollView
        ref={scroll}
        testID="plan-list"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`pt-3 pb-10 ${readable}`}
        refreshControl={<RefreshControl {...pull} />}
      >
        {PLAN_LEVELS.map((level, i) => {
          const s = stepOf(p, level);
          return (
            <Row
              key={level === step ? `selected-${level}` : level}
              onLayout={
                level === step
                  ? (event) => {
                      if (placed.current === step) return;
                      scroll.current?.scrollTo({ y: event.nativeEvent.layout.y, animated: false });
                      placed.current = step;
                    }
                  : undefined
              }
              n={i + 1}
              level={level}
              state={s.state}
              next={p.next === level}
              title={planStepLabel(level)}
              fact={fact(s)}
              note={
                level === "policy" ? policyNote() : level === "context" ? contextNote(s) : undefined
              }
            >
              {action(level)}
            </Row>
          );
        })}
        {p.held
          ? p.languages
              .filter((l) => l.held > 0)
              .map((l) => (
                <Text
                  key={l.locale}
                  testID={`plan-held-${l.locale}`}
                  className="text-muted-foreground px-5 pt-2 text-sm"
                >
                  {t(
                    "{count, plural, one {{count, number} {language} translation waits until the context is decided.} other {{count, number} {language} translations wait until the context is decided.}}",
                    { count: l.held, language: lang(l.locale) },
                  )}
                </Text>
              ))
          : null}
      </ScrollView>
    </View>
  );
}
