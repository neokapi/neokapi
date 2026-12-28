// A correction the server refused, with the person's words beside the text as
// it stands now. They save their words over it or keep the current text, and
// can type on first. The words are kept on the device as they are typed.
import { ApiError, type DeckCard, type ProjectScope } from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { t } from "@neokapi/i18n-react/runtime";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Modal, Pressable, ScrollView, Text, View } from "react-native";

import { markBusy } from "../lib/busy";
import type { DecisionNotice, DecisionVars, Standing } from "../lib/decisions";
import { RunDiff } from "./DiffView";
import { RetryButton } from "./RetryButton";
import { editable, fromSegments, RunEditor, toSegments } from "./RunEditor";
import { RunText } from "./RunText";
import { SafeAreaView } from "./SafeArea";
import { Section } from "./Section";
import { Skeleton } from "./Skeleton";
import { useReadState } from "../lib/readState";

export interface KeptCorrectionProps {
  /** The refused correction, or null while no sheet is open. */
  notice: DecisionNotice | null;
  loadStanding: (v: DecisionVars, signal?: AbortSignal) => Promise<Standing>;
  onEdit: (notice: DecisionNotice, runs: Run[]) => void;
  onSave: (notice: DecisionNotice, card: DeckCard, runs: Run[]) => void;
  onDiscard: (notice: DecisionNotice) => void;
  /** Opens a text as it stands now in its document. */
  onOpen: (scope: ProjectScope, text: Pick<DeckCard, "item" | "blockId" | "locale">) => void;
  onClose: () => void;
}

export function KeptCorrection(props: KeptCorrectionProps) {
  const { notice, onClose } = props;
  const open = notice !== null;
  // An open sheet holds typed words: no update reloads under it.
  useEffect(() => {
    markBusy("kept-correction", open);
    return () => markBusy("kept-correction", false);
  }, [open]);
  return (
    <Modal
      visible={open}
      animationType="slide"
      presentationStyle="pageSheet"
      onRequestClose={onClose}
    >
      {notice?.vars ? (
        <KeptCorrectionBody {...props} key={notice.id} notice={notice} vars={notice.vars} />
      ) : null}
    </Modal>
  );
}

/** Why the correction was not saved, as far as the texts say it. */
function reasonText(standing: Standing): string {
  if (standing.changed) {
    return t(
      "Someone changed this translation after you read it, so your correction was not saved.",
    );
  }
  if (standing.originalChanged) {
    return t("The original changed after you read it, so your correction was not saved.");
  }
  return t("Your correction was not saved.");
}

export function KeptCorrectionBody({
  notice,
  vars,
  loadStanding,
  onEdit,
  onSave,
  onDiscard,
  onOpen,
  onClose,
}: KeptCorrectionProps & { notice: DecisionNotice; vars: DecisionVars }) {
  const mine = vars.runs ?? [];
  const [segments, setSegments] = useState(() => toSegments(mine));
  const canEdit = editable(mine);
  const words = canEdit ? fromSegments(segments) : mine;

  const standing = useQuery({
    queryKey: ["standing", notice.id],
    queryFn: ({ signal }) => loadStanding(vars, signal),
    // The text as it stands is read again each time the sheet opens.
    gcTime: 0,
    retry: false,
  });
  const read = useReadState(standing);
  const now = standing.data;
  const gone = standing.error instanceof ApiError && standing.error.status === 404;

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <View className="border-border flex-row flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b px-4 py-3">
        <Text accessibilityRole="header" className="text-foreground shrink text-lg font-semibold">
          Your correction
        </Text>
        <Pressable
          testID="kept-close"
          accessibilityRole="button"
          accessibilityHint="Your words stay on this device."
          onPress={onClose}
          hitSlop={12}
          className="ml-auto"
        >
          <Text className="text-primary text-base">Close</Text>
        </Pressable>
      </View>
      <ScrollView
        contentContainerClassName="gap-6 p-4"
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode="on-drag"
        automaticallyAdjustKeyboardInsets
      >
        {notice.kind === "refused" && notice.message ? (
          <Text className="text-foreground text-base">{notice.message}</Text>
        ) : now ? (
          <Text className="text-foreground text-base">{reasonText(now)}</Text>
        ) : null}

        {read === "loading" ? <Skeleton shape="text-cards" inset={false} /> : null}
        {read === "away" || read === "failed" ? (
          gone ? (
            <Text testID="kept-gone" className="text-muted-foreground">
              This block is no longer in the project.
            </Text>
          ) : (
            <View className="items-start gap-2">
              <Text className="text-muted-foreground">
                The current text needs a connection. Your words stay on this device.
              </Text>
              {read === "failed" ? (
                <RetryButton
                  testID="kept-retry"
                  size="base"
                  onPress={() => void standing.refetch()}
                />
              ) : null}
            </View>
          )
        ) : null}

        {now ? (
          <>
            <Section title="Original">
              {now.originalChanged ? (
                <RunDiff before={vars.card.source} after={now.card.source} testID="kept-original" />
              ) : (
                <RunText runs={now.card.source} testID="kept-original" />
              )}
            </Section>
            <Section title="Current text">
              {now.texts.map((x) => (
                <Pressable
                  key={x.blockId}
                  testID="kept-current"
                  accessibilityRole="link"
                  accessibilityHint="Opens the document at this block."
                  onPress={() =>
                    onOpen(vars.scope, {
                      item: x.item,
                      blockId: x.blockId,
                      locale: vars.card.locale,
                    })
                  }
                  className="bg-card border-border gap-1 rounded-xl border p-3 active:opacity-70"
                >
                  <RunText runs={x.target} />
                  {now.texts.length > 1 ? (
                    <Text className="text-muted-foreground text-xs">{x.name ?? x.item}</Text>
                  ) : null}
                  {x.reviewed ? (
                    <Text className="text-muted-foreground text-xs">Already approved</Text>
                  ) : null}
                </Pressable>
              ))}
            </Section>
          </>
        ) : null}

        <Section title="Your version">
          {canEdit ? (
            <RunEditor
              segments={segments}
              onChange={(next) => {
                setSegments(next);
                onEdit(notice, fromSegments(next));
              }}
            />
          ) : (
            <RunText runs={mine} testID="kept-mine" />
          )}
          {now ? <RunDiff before={now.texts[0].target} after={words} testID="kept-diff" /> : null}
        </Section>

        <View className="gap-3">
          {now ? (
            <Pressable
              testID="kept-save"
              accessibilityRole="button"
              disabled={words.length === 0}
              onPress={() => onSave(notice, now.card, words)}
              className={`bg-primary items-center rounded-2xl px-4 py-4 active:opacity-80 ${words.length === 0 ? "opacity-40" : ""}`}
            >
              <Text className="text-primary-foreground text-base font-semibold">
                Save my version
              </Text>
              <Text className="text-primary-foreground text-center text-xs">
                It replaces the current text and is approved.
              </Text>
            </Pressable>
          ) : null}
          {now || gone ? (
            <Pressable
              testID="kept-discard"
              accessibilityRole="button"
              onPress={() => onDiscard(notice)}
              className="border-border bg-card items-center rounded-2xl border px-4 py-4 active:opacity-80"
            >
              <Text className="text-foreground text-base font-semibold">
                {gone ? t("Delete my version") : t("Keep the current text")}
              </Text>
            </Pressable>
          ) : null}
        </View>
      </ScrollView>
    </SafeAreaView>
  );
}
