// Preview a change to a pinned term: pick one of the collection's terms,
// type what to say instead, and the server answers what the rule would do
// (GET /:ws/:id/context/impact?kind=term_rule): the blocks it reaches, the
// approvals it would make stale, and the cost of drafting them again, per
// language. Nothing is written; the preview only reads.
import type { ImpactAnswer, Project } from "@neokapi/bowrain-client";
import { useMutation, useQueries, useQueryClient } from "@tanstack/react-query";
import { useLocalSearchParams } from "expo-router";
import { useState } from "react";
import { ActivityIndicator, Pressable, ScrollView, Text, TextInput, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { Chip } from "../../../../../components/explore/parts";
import { useAuth } from "../../../../../lib/auth";
import { languageLabel } from "../../../../../lib/feed";
import { usePinned } from "../../../../../lib/pinned";
import { routeValue } from "../../../../../lib/routeParams";

function Fact({ value, label, tone }: { value: number; label: string; tone?: string }) {
  const { i18n } = useTranslation();
  return (
    <View className="min-w-24 gap-0.5">
      <Text className={`text-2xl font-semibold tabular-nums ${tone ?? "text-foreground"}`}>
        {new Intl.NumberFormat(i18n.language).format(value)}
      </Text>
      <Text className="text-muted-foreground text-sm">{label}</Text>
    </View>
  );
}

function Answer({ ans }: { ans: ImpactAnswer }) {
  const { t, i18n } = useTranslation();
  if (!ans.evaluated) {
    return (
      <Text testID="preview-unsupported" className="text-muted-foreground px-5 text-base">
        {t("pinned.preview.notEvaluated")}
      </Text>
    );
  }
  const perLocale = new Map<string, { would: number; already: number }>();
  for (const s of ans.scopes) {
    for (const l of s.locales) {
      const e = perLocale.get(l.locale) ?? { would: 0, already: 0 };
      e.would += l.would_stale;
      e.already += l.already_stale;
      perLocale.set(l.locale, e);
    }
  }
  return (
    <View testID="preview-answer" className="gap-4">
      <View className="bg-card mx-4 flex-row flex-wrap gap-x-6 gap-y-3 rounded-2xl p-4">
        <Fact value={ans.totals.blocks} label={t("pinned.preview.blocks")} />
        <Fact
          value={ans.totals.would_stale}
          label={t("pinned.preview.wouldStale")}
          tone={ans.totals.would_stale > 0 ? "text-warning-foreground" : undefined}
        />
        <Fact value={ans.totals.collections} label={t("pinned.preview.collections")} />
        <Fact value={ans.totals.token_estimate} label={t("pinned.preview.tokens")} />
      </View>
      {perLocale.size > 0 ? (
        <View className="bg-card mx-4 overflow-hidden rounded-2xl">
          {[...perLocale.entries()].map(([locale, e], i) => (
            <View
              key={locale}
              className={`min-h-11 flex-row items-center justify-between px-4 py-3 ${i > 0 ? "border-border border-t" : ""}`}
            >
              <Text className="text-foreground text-base">
                {languageLabel(locale, i18n.language)}
              </Text>
              <Text className="text-muted-foreground text-sm tabular-nums">
                {t("pinned.preview.localeLine", { would: e.would, already: e.already })}
              </Text>
            </View>
          ))}
        </View>
      ) : null}
    </View>
  );
}

export default function PreviewChange() {
  const { t } = useTranslation();
  const muted = String(useCSSVariable("--color-muted-foreground"));
  const { client } = useAuth();
  const qc = useQueryClient();
  const params = useLocalSearchParams<{ ws: string; project: string; cid: string }>();
  const scope = {
    workspace: routeValue(params.ws) ?? "",
    project: routeValue(params.project) ?? "",
  };
  const cid = routeValue(params.cid) ?? "";
  const pinned = usePinned(scope);
  const terms = (pinned.data?.find((c) => c.id === cid)?.items ?? []).filter(
    (it) => it.ref.kind === "concept",
  );
  // A pinned term is named by its concept; the rule names the wording.
  const concepts = useQueries({
    queries: terms.map((it) => ({
      queryKey: ["concept", scope.workspace, it.ref.id],
      queryFn: ({ signal }: { signal: AbortSignal }) =>
        client.with({ signal }).concept(scope.workspace, it.ref.id),
      staleTime: 5 * 60 * 1000,
    })),
  });
  // The rule names the wording in the project's source language.
  const source = qc
    .getQueryData<Project[]>(["projects", scope.workspace])
    ?.find((p) => p.id === scope.project)?.default_source_language;
  const lang = (l: string) => l.split(/[-_]/)[0];
  const wordings = terms.map((it, i) => {
    const all = concepts[i]?.data?.terms ?? [];
    const inSource = source ? all.find((x) => lang(x.locale) === lang(source)) : undefined;
    return (inSource ?? all[0])?.text ?? it.ref.label ?? "";
  });
  const [picked, setPicked] = useState(0);
  const [replacement, setReplacement] = useState("");
  const term = wordings[picked] ?? "";
  const impact = useMutation({
    mutationFn: () => client.impactOfTermRule(scope, { term, replacement: replacement.trim() }),
  });
  const ready = term !== "" && replacement.trim() !== "";

  return (
    <ScrollView
      testID="pinned-preview-screen"
      className="bg-background flex-1"
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerClassName="gap-4 pt-2 pb-10"
    >
      <Text className="text-muted-foreground px-5 text-sm uppercase">
        {t("pinned.preview.term")}
      </Text>
      <ScrollView
        horizontal
        showsHorizontalScrollIndicator={false}
        contentContainerClassName="gap-2 px-4"
      >
        {wordings.map((w, i) => (
          <Chip
            key={terms[i].ref.id}
            testID={`preview-term-${terms[i].ref.id}`}
            label={w || terms[i].ref.id}
            selected={i === picked}
            onPress={() => {
              setPicked(i);
              impact.reset();
            }}
          />
        ))}
      </ScrollView>
      <View className="gap-2 px-4">
        <Text className="text-muted-foreground px-1 text-sm uppercase">
          {t("pinned.preview.insteadLabel")}
        </Text>
        <TextInput
          testID="preview-replacement"
          value={replacement}
          onChangeText={(v) => {
            setReplacement(v);
            impact.reset();
          }}
          placeholder={t("pinned.preview.insteadPlaceholder")}
          placeholderTextColor={muted}
          autoCapitalize="none"
          accessibilityLabel={t("pinned.preview.insteadLabel")}
          className="bg-card border-border text-foreground min-h-11 rounded-xl border px-3 text-base"
        />
        <Pressable
          testID="preview-run"
          accessibilityRole="button"
          disabled={!ready || impact.isPending}
          onPress={() => impact.mutate()}
          className={`bg-primary min-h-11 flex-row items-center justify-center gap-2 rounded-full px-5 active:opacity-80 ${
            !ready ? "opacity-40" : ""
          }`}
        >
          {impact.isPending ? <ActivityIndicator color="white" /> : null}
          <Text className="text-primary-foreground text-base font-semibold">
            {t("pinned.preview.run")}
          </Text>
        </Pressable>
      </View>
      {impact.data ? (
        <Answer ans={impact.data} />
      ) : impact.isError ? (
        <Text className="text-reject px-5 text-sm">{t("common.loadFailed")}</Text>
      ) : null}
    </ScrollView>
  );
}
