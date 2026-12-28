// A decision's page: the decision, then the context it was made under beside
// the context now (GET /:ws/:id/context/decision). When the two differ, the
// card reads as stale. Every decision offers Send back, which opens the
// language's deck so the translation can be reviewed again, and Re-draft,
// which asks the
// server to draft the block again into that language under the context in
// force now (POST /:ws/:id/context/redraft); the new draft lands in review
// like any draft. Below the card, the decision's shelves as the server
// answers them.
import type {
  DecisionContextAnswer,
  GoverningContext,
  NeighboursAnswer,
  ProjectScope,
  RelationSubject,
} from "@neokapi/bowrain-client";
import { useMutation, useQuery } from "@tanstack/react-query";
import { router } from "expo-router";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { useAuth } from "../../lib/auth";
import { exploreKeys, pointName } from "../../lib/explore";
import { languageLabel } from "../../lib/feed";
import { NodeShelves } from "./NodeShelves";
import { statusLabel } from "./WhyRows";
import { KindIcon } from "./parts";
import { OnlineOnly } from "../OnlineOnly";
import { QueryState } from "../List";
import { ButtonSpinner } from "../Spinner";

function useDecision(scope: ProjectScope, decision: string) {
  const { client } = useAuth();
  return useQuery({
    queryKey: exploreKeys.decision(scope, decision),
    queryFn: ({ signal }) => client.with({ signal }).contextDecision(scope, decision),
    enabled: decision !== "",
  });
}

/** One governing context as labelled lines: the place, the voice, the terms. */
function ContextLines({ ctx, testID }: { ctx: GoverningContext | undefined; testID: string }) {
  if (!ctx) {
    return (
      <Text testID={testID} className="text-muted-foreground text-sm">
        Not available here
      </Text>
    );
  }
  const voice = ctx.voice
    ? [ctx.voice.name || ctx.voice.id, ctx.voice.revision ? `r${ctx.voice.revision}` : null]
        .filter(Boolean)
        .join(" ")
    : t("none");
  return (
    <View testID={testID} className="gap-1">
      <Text className="text-foreground text-sm">{pointName(ctx.point, t("Project default"))}</Text>
      <Text className="text-foreground text-sm">{t("Voice: {voice}", { voice })}</Text>
      <Text className="text-foreground text-sm">
        {t("{count, plural, one {{count} term} other {{count} terms}}", { count: ctx.terms })}
      </Text>
    </View>
  );
}

/** "Approved under" against "now", and what to do about a stale approval. */
function StaleCard({ scope, ctx }: { scope: ProjectScope; ctx: DecisionContextAnswer }) {
  const stale = ctx.check === "differs" || ctx.changes.length > 0;
  const d = ctx.decision;
  const locale = d.variant;
  const at = d.at ? new Date(d.at).toLocaleDateString(activeLocale()) : "";
  const { client } = useAuth();
  const redraft = useMutation({
    mutationFn: () =>
      client.redraft(scope, {
        decision: ctx.subject.ref.id || `${d.document}|${d.unit}|${d.variant}`,
      }),
  });
  const queued = redraft.isSuccess;
  return (
    <View
      testID="decision-card"
      className={`mx-4 gap-3 rounded-2xl border-2 p-4 ${stale ? "bg-warning border-prism-2" : "bg-card border-border"}`}
    >
      <View className="flex-row items-center gap-1.5">
        <KindIcon kind="decision" />
        <Text className="text-muted-foreground text-xs uppercase">
          {stale ? t("Approved under another context") : t("Decision")}
        </Text>
      </View>
      <Text className="text-foreground text-lg font-semibold">
        {[
          (d.status || d.review_state) && statusLabel(d.status || d.review_state || ""),
          locale && languageLabel(locale, activeLocale()),
        ]
          .filter(Boolean)
          .join(" · ")}
      </Text>
      <Text className="text-muted-foreground text-sm">
        {[d.actor, at, d.path || d.document].filter(Boolean).join(" · ")}
      </Text>
      <View className="flex-row gap-3">
        <View className="flex-1 gap-1">
          <Text className="text-muted-foreground text-xs uppercase">{t("Approved under")}</Text>
          <ContextLines ctx={ctx.then} testID="decision-then" />
        </View>
        <View className="flex-1 gap-1">
          <Text className="text-muted-foreground text-xs uppercase">{t("Now")}</Text>
          <ContextLines ctx={ctx.now} testID="decision-now" />
        </View>
      </View>
      {ctx.changes.length > 0 ? (
        <View className="gap-1" testID="decision-changes">
          {ctx.changes.slice(0, 5).map((c, i) => {
            return (
              <Text key={i} className="text-foreground text-sm">
                {changeLine(c)}
              </Text>
            );
          })}
        </View>
      ) : null}
      {locale ? (
        <View className="flex-row gap-3 pt-1">
          <Pressable
            testID="decision-send-back"
            accessibilityRole="button"
            disabled={!locale}
            onPress={() =>
              router.push({
                pathname: "/[ws]/[project]/[locale]",
                params: { ws: scope.workspace, project: scope.project, locale },
              })
            }
            className="bg-corrective min-h-11 flex-1 items-center justify-center rounded-full px-4 active:opacity-80"
          >
            <Text className="text-corrective-foreground text-base font-semibold">Send back</Text>
          </Pressable>
          <OnlineOnly className="min-h-11 flex-1 rounded-full">
            <Pressable
              testID="decision-redraft"
              accessibilityRole="button"
              accessibilityState={{
                disabled: queued || redraft.isPending,
                busy: redraft.isPending,
              }}
              disabled={queued || redraft.isPending}
              onPress={() => redraft.mutate()}
              className={`bg-primary min-h-11 flex-1 flex-row items-center justify-center gap-2 rounded-full px-4 active:opacity-80 ${
                queued ? "opacity-60" : ""
              }`}
            >
              {redraft.isPending ? <ButtonSpinner color="white" /> : null}
              <Text className="text-primary-foreground text-base font-semibold">
                {queued ? t("Re-draft queued") : t("Re-draft")}
              </Text>
            </Pressable>
          </OnlineOnly>
        </View>
      ) : null}
      {queued ? (
        <Text testID="decision-redraft-queued" className="text-foreground text-sm">
          {t("A new {language} draft is on its way. It lands in review like any draft.", {
            language: languageLabel(locale, activeLocale()),
          })}
        </Text>
      ) : redraft.isError ? (
        <Text testID="decision-redraft-failed" className="text-reject text-sm">
          The re-draft could not be queued
        </Text>
      ) : null}
    </View>
  );
}

export function DecisionPage({
  scope,
  node,
  answer,
  onOpen,
}: {
  scope: ProjectScope;
  node: string;
  answer: NeighboursAnswer;
  onOpen: (ref: RelationSubject) => void;
}) {
  const ctx = useDecision(scope, answer.subject.ref.id);
  return (
    <View className="gap-1">
      {ctx.data ? (
        <StaleCard scope={scope} ctx={ctx.data} />
      ) : (
        <QueryState query={ctx} shape="card" size="section" />
      )}
      <NodeShelves
        scope={scope}
        node={node}
        subject="decision"
        shelves={answer.shelves}
        onOpen={onOpen}
      />
    </View>
  );
}

/** One change between a decision's context and now: "Voice: Product → Support". */
function changeLine(c: { aspect: string; subject?: string; from?: string; to?: string }): string {
  const none = t("none");
  const from = c.from || none;
  const to = c.to || none;
  switch (c.aspect) {
    case "point":
      return t("Place: {from} → {to}", { from, to });
    case "voice":
      return t("Voice: {from} → {to}", { from, to });
    case "terms":
      return t("Term {subject}: {from} → {to}", { subject: c.subject ?? "", from, to });
    case "constraints":
      return t("Limit: {from} → {to}", { from, to });
    default:
      return `${c.aspect}: ${from} → ${to}`;
  }
}
