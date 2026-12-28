// A thing's page in Explore: a block, a term, a voice profile, a place, a file, or any other
// node of the context graph, written `kind:id` in the `ref` parameter. The
// trail at the top is the page's altitude: the project, then the place and
// the file above the node. A chip opens that level; Back returns along the
// way the person came. Below it the page draws the node's card and a shelf
// per kind of connection; a place also draws its files as a map. The header
// shares the page's link and opens it on the web.
import type { MapTile, NavItem, RelationSubject } from "@neokapi/bowrain-client";
import { trailOf } from "@neokapi/context-explorer/explore/model.ts";
import { useQueryClient } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useEffect } from "react";
import { Pressable, RefreshControl, ScrollView, Text, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { kindLabel } from "../../../../../../lib/labels";

import { BlockPage } from "../../../../../../components/explore/BlockPage";
import { DecisionPage } from "../../../../../../components/explore/DecisionPage";
import { ExploreMap } from "../../../../../../components/explore/ExploreMap";
import { NodeShelves } from "../../../../../../components/explore/NodeShelves";
import { KindIcon, Trail, type TrailChip } from "../../../../../../components/explore/parts";
import { PinButton } from "../../../../../../components/explore/PinButton";
import { ShareActions } from "../../../../../../components/explore/ShareActions";
import { TermPage } from "../../../../../../components/explore/TermPage";
import { VoicePage } from "../../../../../../components/explore/VoicePage";
import { QueryState } from "../../../../../../components/List";
import {
  itemTitle,
  openNode,
  openWhy,
  parseRef,
  refString,
  tileRef,
  useExploreMap,
  useNode,
  useProjectName,
} from "../../../../../../lib/explore";
import { useColumnWidth, useWide } from "../../../../../../components/Pane";
import { useLinkedPage } from "../../../../../../lib/linkedPage";
import { usePullRefresh } from "../../../../../../lib/pullRefresh";
import { useRecentProject } from "../../../../../../lib/recentProject";
import { isRefused } from "../../../../../../lib/refusal";
import { routeValue } from "../../../../../../lib/routeParams";
import { useNoteShown } from "../../../../../../lib/shownData";
import { readable } from "../../../../../../lib/wide";

/** A place's files, laid out as a map. */
function PlaceMap({ ws, project, point }: { ws: string; project: string; point: string }) {
  const width = useColumnWidth();
  const map = useExploreMap({ workspace: ws, project }, point);
  const tiles = map.data?.tiles ?? [];
  const open = (tile: MapTile) => {
    const ref = tileRef(tile);
    if (ref) openNode(ws, project, ref);
  };
  if (!map.data) return <QueryState query={map} shape="map" />;
  if (tiles.length === 0) return null;
  const w = width - 32;
  return (
    <View className="gap-2.5 py-3">
      <View className="flex-row items-baseline gap-2 px-5">
        <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
          Files
        </Text>
        <Text className="text-muted-foreground text-base tabular-nums">{tiles.length}</Text>
      </View>
      <View className="px-4">
        <ExploreMap tiles={tiles} width={w} height={Math.round(w * 0.6)} onOpen={open} />
      </View>
    </View>
  );
}

/** The card of a node with no page of its own: its kind and its name. */
function NodeCard({ subject }: { subject: NavItem }) {
  return (
    <View className="bg-card border-border mx-4 gap-2 rounded-2xl border p-4">
      <View className="flex-row items-center gap-1.5">
        <KindIcon kind={subject.ref.kind} />
        <Text className="text-muted-foreground text-xs uppercase">
          {kindLabel(subject.ref.kind)}
        </Text>
      </View>
      <Text className="text-foreground text-2xl font-semibold">
        {itemTitle(subject, t("Project default"))}
      </Text>
    </View>
  );
}

/** "View in document": the block's document, in the app, at the block. */
function DocumentLink({
  ws,
  project,
  document,
  unit,
  locales,
}: {
  ws: string;
  project: string;
  document: string;
  unit?: string;
  locales: string[];
}) {
  return (
    <Pressable
      testID="explore-view-document"
      accessibilityRole="link"
      accessibilityHint="Opens the file at this block"
      onPress={() =>
        router.push({
          pathname: "/explore/[ws]/[project]/document",
          params: { ws, project, item: document, unit, locales: locales.join(",") },
        })
      }
      className="min-h-11 flex-row items-center self-start active:opacity-70"
    >
      <Text className="text-primary text-base font-semibold">View in document</Text>
    </Pressable>
  );
}

/** The "Why this?" link under a block's card. */
function WhyLink({ onPress }: { onPress: () => void }) {
  return (
    <Pressable
      testID="explore-why"
      accessibilityRole="button"
      onPress={onPress}
      className="min-h-11 flex-row items-center self-start active:opacity-70"
    >
      <Text className="text-primary text-base font-semibold">Why this?</Text>
    </Pressable>
  );
}

export default function NodeScreen() {
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    ref: string;
    label?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  useLinkedPage(ws, project);
  return (
    <NodePage
      ws={ws}
      project={project}
      at={routeValue(params.ref)}
      label={routeValue(params.label)}
    />
  );
}

/** The page of one thing in the project, named by its reference (`kind:id`). */
export function NodePage({
  ws,
  project,
  at,
  label,
  onAbsent,
}: {
  ws: string;
  project: string;
  at: string | undefined;
  label?: string;
  /** Called when the thing is gone, or closed to this person. */
  onAbsent?: () => void;
}) {
  const qc = useQueryClient();
  const parsed = parseRef(at);
  const node = parsed ? refString(parsed) : "";
  const scope = { workspace: ws, project };
  const answer = useNode(scope, node);
  useNoteShown(answer.dataUpdatedAt);
  const absent = isRefused(answer.error);
  useEffect(() => {
    if (absent) onAbsent?.();
  }, [absent, onAbsent]);
  const recent = useRecentProject();
  const listedName = useProjectName(ws, project);
  const pull = usePullRefresh(() =>
    qc.invalidateQueries({ predicate: (q) => String(q.queryKey[0]).startsWith("explore-") }),
  );

  const open = (ref: RelationSubject) => openNode(ws, project, ref);
  const subject: NavItem | undefined = answer.data
    ? {
        ...answer.data.subject,
        ref: {
          ...answer.data.subject.ref,
          label: answer.data.subject.ref.label || label,
        },
      }
    : undefined;

  const wide = useWide();
  const recentName = recent?.ws === ws && recent.project === project ? recent.name : undefined;
  const steps: TrailChip[] = [
    {
      key: "project",
      label: recentName ?? listedName ?? t("Project"),
      // In a wide window the project's map is beside the page.
      onPress: wide ? undefined : () => router.dismissTo("/context"),
    },
    ...(subject
      ? trailOf(subject).map((s, i) => ({
          key: `${i}:${s.ref ? refString(s.ref) : ""}`,
          label:
            s.ref?.kind === "point" ? itemTitle({ ref: s.ref }, t("Project default")) : s.label,
          kind: s.ref?.kind,
          onPress: s.ref ? () => open(s.ref!) : undefined,
        }))
      : []),
  ];

  const kind = parsed?.kind;
  const title = kind ? kindLabel(kind) : t("Explore");

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{
          title,
          headerRight: parsed
            ? () => (
                <ShareActions
                  ws={ws}
                  project={project}
                  node={parsed}
                  title={subject ? itemTitle(subject, t("Project default")) : undefined}
                />
              )
            : undefined,
        }}
      />
      <ScrollView
        testID="explore-node"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`gap-2 pb-10 ${readable}`}
        refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
      >
        <Trail steps={steps} />
        {!parsed ? (
          <Text className="text-muted-foreground px-5 text-base">This link has no page.</Text>
        ) : answer.data && subject ? (
          kind === "block" ? (
            <BlockPage
              scope={scope}
              node={node}
              answer={{ ...answer.data, subject }}
              onOpen={open}
              actions={
                <View className="flex-row flex-wrap items-center gap-4">
                  <PinButton scope={scope} subject={{ ...subject.ref, label: subject.text }} />
                  <WhyLink onPress={() => openWhy(ws, project, { block: parsed.id })} />
                  {subject.document ? (
                    <DocumentLink
                      ws={ws}
                      project={project}
                      document={subject.document}
                      unit={answer.data.content?.unit}
                      locales={(answer.data.content?.targets ?? []).flatMap((x) =>
                        x.locale ? [x.locale] : [],
                      )}
                    />
                  ) : null}
                </View>
              }
            />
          ) : kind === "decision" ? (
            <DecisionPage
              scope={scope}
              node={node}
              answer={{ ...answer.data, subject }}
              onOpen={open}
            />
          ) : kind === "concept" ? (
            <TermPage
              scope={scope}
              node={node}
              answer={{ ...answer.data, subject }}
              onOpen={open}
            />
          ) : kind === "voice" ? (
            <VoicePage
              scope={scope}
              node={node}
              answer={{ ...answer.data, subject }}
              onOpen={open}
            />
          ) : (
            <View className="gap-1">
              <NodeCard subject={subject} />
              {kind === "point" ? <PlaceMap ws={ws} project={project} point={parsed.id} /> : null}
              <NodeShelves
                scope={scope}
                node={node}
                subject={parsed.kind}
                shelves={answer.data.shelves}
                onOpen={open}
              />
            </View>
          )
        ) : (
          <QueryState query={answer} shape="detail" />
        )}
      </ScrollView>
    </View>
  );
}
