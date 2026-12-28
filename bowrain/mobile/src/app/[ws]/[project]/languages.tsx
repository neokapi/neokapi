// The languages a person reviews in one project, and, for someone who manages
// the project, its languages and how involved its reviewers are. On a first
// visit it is the review setup; afterwards it is the same screen as a setting.
// The server says what the person may follow (GET /:ws/:id/review/languages)
// and files a project-language change as a recipe change for the next sync.
// A manager may also set the involvement for a product or channel in place of
// the project's; the server decides which setting applies where.
import {
  overridePoints,
  pointKey,
  pointLabel,
  projectLanguagesAfterSync,
  type InvolvementOverride,
  planLevelOf,
  type ReviewInvolvement,
  type ReviewPlan,
} from "@neokapi/bowrain-client";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useState } from "react";
import { Alert, Pressable, ScrollView, Switch, Text, TextInput, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { involvementLabel } from "../../../lib/labels";

import { Cell, Section, useRowsOff } from "../../../components/Grouped";
import { QueryState } from "../../../components/List";
import { useAuth } from "../../../lib/auth";
import { languageLabel } from "../../../lib/feed";
import { inboxKey } from "../../../lib/home";
import { reviewLanguagesKey } from "../../../lib/languages";
import { reviewPlanKey } from "../../../lib/plan";
import { planStepRoute } from "../../../lib/reviewNav";
import { OnlineOnly } from "../../../components/OnlineOnly";
import { useOnline } from "../../../lib/online";
import { useReadState } from "../../../lib/readState";
import { errorText } from "../../../lib/serverError";
import { readable } from "../../../lib/wide";

const INVOLVEMENTS: readonly ReviewInvolvement[] = ["context", "interfaces", "every"];

/** A row with a switch, for a project language. */
function ToggleRow({
  testID,
  title,
  value,
  detail,
  onChange,
}: {
  testID: string;
  title: string;
  value: boolean;
  detail?: string;
  onChange: (on: boolean) => void;
}) {
  const off = useRowsOff();
  return (
    <View className="min-h-[48px] flex-row items-center gap-3 px-4 py-2.5">
      <View className="flex-1">
        <Text className="text-foreground text-base">{title}</Text>
        {detail ? <Text className="text-muted-foreground text-xs">{detail}</Text> : null}
      </View>
      <Switch
        testID={testID}
        accessibilityLabel={title}
        value={value}
        disabled={off}
        onValueChange={onChange}
      />
    </View>
  );
}

export default function ReviewLanguagesScreen() {
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    setup?: string;
    next?: string;
  }>();
  const { ws, project } = params;
  const setup = params.setup === "1";
  const { client } = useAuth();
  const qc = useQueryClient();
  const lang = (l: string) => languageLabel(l, activeLocale());

  const languages = useQuery({
    queryKey: reviewLanguagesKey(ws, project),
    queryFn: ({ signal }) => client.with({ signal }).reviewLanguages(ws, project),
  });
  const online = useOnline();
  useReadState(languages);
  const canManage = languages.data?.canManage ?? false;
  const plan = useQuery({
    queryKey: reviewPlanKey(ws, project),
    queryFn: ({ signal }) => client.with({ signal }).reviewPlan({ workspace: ws, project }),
    enabled: canManage,
  });

  // The person's choice before it is saved; null until they change it.
  const [picked, setPicked] = useState<string[] | null>(null);
  const [adding, setAdding] = useState("");
  const followed = picked ?? languages.data?.followed ?? [];

  const failed = (e: Error) => Alert.alert(t("That didn't go through"), errorText(e));
  const save = useMutation({
    mutationFn: () => client.setFollowedLanguages(ws, project, followed),
    onSuccess: (next) => {
      qc.setQueryData(reviewLanguagesKey(ws, project), next);
      void qc.invalidateQueries({ queryKey: inboxKey });
      void qc.invalidateQueries({ queryKey: reviewPlanKey(ws, project) });
      const step = planLevelOf(params.next);
      if (setup && step) {
        router.replace(planStepRoute(ws, project, step, next.followed));
      } else {
        router.back();
      }
    },
    onError: failed,
  });
  const toggleProject = useMutation({
    mutationFn: (v: { locale: string; enabled: boolean }) =>
      client.setProjectLanguage(ws, project, v.locale, v.enabled),
    onSuccess: (next) => {
      qc.setQueryData(reviewLanguagesKey(ws, project), next);
      setAdding("");
    },
    onError: failed,
  });
  // The tick moves on the tap. The plan is recomputed over the whole project,
  // so it is refreshed in the background and the earlier choice comes back
  // only when the save fails.
  const involve = useMutation({
    mutationFn: (v: ReviewInvolvement) => client.setInvolvement({ workspace: ws, project }, v),
    onMutate: async (v) => {
      const key = reviewPlanKey(ws, project);
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<ReviewPlan>(key);
      if (before) qc.setQueryData<ReviewPlan>(key, { ...before, involvement: v });
      return { before };
    },
    onError: (e, _v, ctx) => {
      if (ctx?.before) qc.setQueryData(reviewPlanKey(ws, project), ctx.before);
      failed(e);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: reviewPlanKey(ws, project) }),
  });
  // The point being edited: an override's key, "new" while a point is
  // chosen for a new one, or null.
  const [editing, setEditing] = useState<string | null>(null);
  const [newPoint, setNewPoint] = useState<Record<string, string> | null>(null);
  // Overrides save as a whole list. The rows change on the tap, as the
  // involvement does, and come back as they were only when the save fails.
  const override = useMutation({
    mutationFn: (next: InvolvementOverride[]) =>
      client.setInvolvementOverrides(
        { workspace: ws, project },
        next.map((o) => ({ coordinates: o.coordinates, involvement: o.involvement })),
      ),
    onMutate: async (next) => {
      const key = reviewPlanKey(ws, project);
      await qc.cancelQueries({ queryKey: key });
      const before = qc.getQueryData<ReviewPlan>(key);
      if (before) qc.setQueryData<ReviewPlan>(key, { ...before, overrides: next });
      setEditing(null);
      setNewPoint(null);
      return { before };
    },
    onError: (e, _v, ctx) => {
      if (ctx?.before) qc.setQueryData(reviewPlanKey(ws, project), ctx.before);
      failed(e);
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: reviewPlanKey(ws, project) }),
  });

  const title = setup ? t("Set up review") : t("Languages you review");
  const l = languages.data;
  if (!l) {
    return (
      <View className="bg-background flex-1">
        <Stack.Screen options={{ title }} />
        <QueryState query={languages} shape="sections" size="screen" />
      </View>
    );
  }

  const after = projectLanguagesAfterSync(l);
  const projectRows = [...new Set([...l.project, ...after])];
  const confirmProject = (locale: string, enabled: boolean) =>
    Alert.alert(
      enabled
        ? t("Turn on {language}?", { language: lang(locale) })
        : t("Turn off {language}?", { language: lang(locale) }),
      t("This files a change to the project settings. It applies on the next sync."),
      [
        { text: t("Cancel"), style: "cancel" },
        {
          text: enabled ? t("Turn on") : t("Turn off"),
          onPress: () => toggleProject.mutate({ locale, enabled }),
        },
      ],
    );
  const togglePick = (locale: string) =>
    setPicked(
      followed.includes(locale) ? followed.filter((x) => x !== locale) : [...followed, locale],
    );
  const confirmed = plan.data?.coordinates.confirmed;
  const overrides = plan.data?.overrides ?? [];
  const setOverride = (coordinates: Record<string, string>, involvement: ReviewInvolvement) => {
    const key = pointKey(coordinates);
    const rest = overrides.filter((o) => pointKey(o.coordinates) !== key);
    override.mutate([...rest, { coordinates, involvement, collections: 0 }]);
  };
  const removeOverride = (key: string) =>
    override.mutate(overrides.filter((o) => pointKey(o.coordinates) !== key));
  const levels = (point: Record<string, string>, current?: ReviewInvolvement) =>
    INVOLVEMENTS.map((v) => (
      <Cell
        key={v}
        testID={`follow-override-level-${v}`}
        title={involvementLabel(v)}
        selected={current === v}
        onPress={() => setOverride(point, v)}
      />
    ));

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title }} />
      <ScrollView
        testID="follow-screen"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`gap-7 pt-4 pb-12 ${readable}`}
        keyboardShouldPersistTaps="handled"
      >
        {canManage ? (
          <Section header={t("Products and channels")}>
            <Cell
              testID="follow-coordinates"
              icon="grid"
              tile="violet"
              title="Where context applies"
              value={
                confirmed === undefined
                  ? undefined
                  : confirmed
                    ? t("Confirmed")
                    : t("Not confirmed")
              }
              chevron
              onPress={() =>
                router.push({
                  pathname: "/[ws]/[project]/coordinates",
                  params: { ws, project, languages: followed.join(",") },
                })
              }
            />
          </Section>
        ) : null}

        {canManage ? (
          <Section
            needsConnection
            header={t("Project languages")}
            footer={t(
              "A change goes to the project settings on the next sync and shows in the feed.",
            )}
          >
            {projectRows.map((locale) => {
              const on = after.includes(locale);
              const changing = on !== l.project.includes(locale);
              return (
                <ToggleRow
                  key={locale}
                  testID={`follow-project-${locale}`}
                  title={lang(locale)}
                  value={on}
                  detail={changing ? t("After the next sync") : undefined}
                  onChange={(v) => confirmProject(locale, v)}
                />
              );
            })}
            <View className="flex-row items-center gap-2 px-4 py-2">
              <TextInput
                testID="follow-project-add-input"
                accessibilityLabel="Add a language, such as de"
                className="text-foreground flex-1 py-2 text-base"
                placeholder="Add a language, such as de"
                value={adding}
                onChangeText={setAdding}
                autoCapitalize="none"
                autoCorrect={false}
                editable={online}
              />
              <Pressable
                testID="follow-project-add"
                accessibilityRole="button"
                disabled={!online || adding.trim() === ""}
                onPress={() => confirmProject(adding.trim(), true)}
                className="bg-chip rounded-full px-3 py-1.5 disabled:opacity-40"
              >
                <Text className="text-chip-foreground text-sm font-semibold">Add</Text>
              </Pressable>
            </View>
          </Section>
        ) : null}

        {canManage && plan.data ? (
          <Section needsConnection header={t("Involvement")}>
            {INVOLVEMENTS.map((v) => (
              <Cell
                key={v}
                testID={`follow-involvement-${v}`}
                title={involvementLabel(v)}
                selected={plan.data.involvement === v}
                onPress={() => involve.mutate(v)}
              />
            ))}
          </Section>
        ) : null}

        {canManage && plan.data ? (
          <Section
            needsConnection
            header={t("Involvement by product or channel")}
            footer={t(
              "A setting here replaces the project's involvement for that content. Where two settings apply, the one that is more specific wins.",
            )}
          >
            {overrides.map((o) => {
              const key = pointKey(o.coordinates);
              const point = pointLabel(o.coordinates);
              const level = involvementLabel(o.involvement);
              return (
                <View key={key}>
                  <Cell
                    testID={`follow-override-${key}`}
                    title={point}
                    value={level}
                    accessibilityLabel={t("{point}: {level}", { point, level })}
                    chevron
                    onPress={() => setEditing(editing === key ? null : key)}
                  />
                  {editing === key ? (
                    <>
                      {levels(o.coordinates, o.involvement)}
                      <Cell
                        testID="follow-override-remove"
                        title="Remove this setting"
                        destructive
                        onPress={() => removeOverride(key)}
                      />
                    </>
                  ) : null}
                </View>
              );
            })}
            {editing === "new" ? (
              newPoint ? (
                <>
                  <Cell
                    testID="follow-override-new-point"
                    title={pointLabel(newPoint)}
                    value={t("Choose the involvement")}
                  />
                  {levels(newPoint)}
                </>
              ) : (
                overridePoints(plan.data.coordinates.points, overrides).map((c) => (
                  <Cell
                    key={pointKey(c)}
                    testID={`follow-override-point-${pointKey(c)}`}
                    title={pointLabel(c)}
                    chevron
                    onPress={() => setNewPoint(c)}
                  />
                ))
              )
            ) : (
              <Cell
                testID="follow-override-add"
                icon="add"
                tile="green"
                title="Set involvement for a product or channel"
                onPress={() => {
                  setNewPoint(null);
                  setEditing("new");
                }}
              />
            )}
          </Section>
        ) : null}

        <Section
          header={t("Languages you review")}
          footer={t(
            "Only these appear in your Review tab. Everyone who reviews a language shares its one queue.",
          )}
        >
          {l.allowed.length === 0 ? (
            <Cell
              testID="follow-mine-none"
              title="You don't have review permission for any language in this project."
            />
          ) : (
            l.allowed.map((locale) => (
              <Cell
                key={locale}
                testID={`follow-mine-${locale}`}
                title={lang(locale)}
                selected={followed.includes(locale)}
                onPress={() => togglePick(locale)}
              />
            ))
          )}
        </Section>

        <View className="px-4">
          <OnlineOnly className="min-h-14">
            <Pressable
              testID="follow-save"
              accessibilityRole="button"
              disabled={save.isPending}
              onPress={() => save.mutate()}
              className="bg-primary items-center rounded-2xl py-4 active:opacity-80 disabled:opacity-50"
            >
              <Text className="text-primary-foreground text-base font-semibold">Save</Text>
            </Pressable>
          </OnlineOnly>
        </View>
      </ScrollView>
    </View>
  );
}
