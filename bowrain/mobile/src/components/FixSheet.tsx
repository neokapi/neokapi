// The fix sheet: why the translation is not right, the ready-made fixes the
// server computed for that reason, an editor with the codes locked, and a
// rejection with the reason when no fix fits. A fix approves the corrected
// translation in one change set; a rejection asks for another draft. Opened
// for a rejection (the left swipe), the sheet shows the reasons and the note
// first, with the fixes one tap away.
import {
  ApiError,
  FIX_REASONS,
  RequestTimeoutError,
  type DeckCard,
  type FixCandidate,
  type FixCandidates,
  type FixReason,
} from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import {
  ActivityIndicator,
  Modal,
  Pressable,
  ScrollView,
  Text,
  TextInput,
  View,
} from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { SafeAreaView } from "./SafeArea";

import { RunDiff, ServerDiff } from "./DiffView";
import { RetryButton } from "./RetryButton";
import { editable, fromSegments, RunEditor, toSegments, type Segment } from "./RunEditor";
import { markBusy } from "../lib/busy";
import { RunText } from "./RunText";
import { Section } from "./Section";
import { fixKindLabel, reasonLabel } from "../lib/labels";
import { MAX_DECISION_NOTE } from "@neokapi/contract-types";
import { useOnline } from "../lib/online";
import { useReadState } from "../lib/readState";

/**
 * Whether ready-made fixes failed because they took too long: the client's
 * bound passed, or the load balancer gave up first (504). An AI suggestion
 * waits for a model, so this is a slow answer, not a lost connection.
 */
export function tookTooLong(err: unknown): boolean {
  return err instanceof RequestTimeoutError || (err instanceof ApiError && err.status === 504);
}

export interface FixSheetProps {
  card: DeckCard | null;
  /** Read the fix candidates; null when the server offers none. */
  loadFixes: (
    card: DeckCard,
    reason: FixReason | undefined,
    ai: boolean,
    signal?: AbortSignal,
  ) => Promise<FixCandidates | null>;
  onFix: (card: DeckCard, runs: Run[], reasons: FixReason[]) => void;
  onReject: (card: DeckCard, reasons: FixReason[], note: string) => void;
  onClose: () => void;
  /** Open on the rejection rather than the fixes. */
  mode?: "fix" | "reject";
}

export function FixSheet(props: FixSheetProps) {
  // An open sheet holds a reason, a note or an edit: no update reloads under it.
  const open = props.card !== null;
  useEffect(() => {
    markBusy("fix-sheet", open);
    return () => markBusy("fix-sheet", false);
  }, [open]);
  return (
    <Modal
      visible={props.card !== null}
      animationType="slide"
      presentationStyle="pageSheet"
      onRequestClose={props.onClose}
    >
      {props.card ? <FixSheetBody {...props} card={props.card} key={props.card.key} /> : null}
    </Modal>
  );
}

export function FixSheetBody({
  card,
  loadFixes,
  onFix,
  onReject,
  onClose,
  mode: initialMode = "fix",
}: FixSheetProps & { card: DeckCard }) {
  const [mode, setMode] = useState(initialMode);
  const rejecting = mode === "reject";
  const [reason, setReason] = useState<FixReason | undefined>(undefined);
  const [ai, setAi] = useState(false);
  const [segments, setSegments] = useState<Segment[] | null>(null);
  const [note, setNote] = useState("");
  const reasons = reason ? [reason] : [];

  const fixes = useQuery({
    queryKey: ["fixes", card.key, card.targetRevision, reason ?? "", ai],
    queryFn: ({ signal }) => loadFixes(card, reason, ai, signal),
    enabled: !rejecting,
    // An offline reviewer still edits and rejects; fixes need the server.
    retry: false,
  });

  const online = useOnline();
  const read = useReadState(fixes);
  const edited = segments ? fromSegments(segments) : null;

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <View className="border-border flex-row flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b px-4 py-3">
        <Text className="text-foreground shrink text-lg font-semibold">
          {rejecting ? t("Reject the translation") : t("Fix the translation")}
        </Text>
        <Pressable
          testID="fix-close"
          accessibilityRole="button"
          onPress={onClose}
          hitSlop={12}
          className="ml-auto"
        >
          <Text className="text-primary text-base">Cancel</Text>
        </Pressable>
      </View>
      {/* Inset for the keyboard, so the editor and its buttons stay reachable;
          a drag down the sheet closes the keyboard. */}
      <ScrollView
        contentContainerClassName="gap-6 p-4"
        keyboardShouldPersistTaps="handled"
        keyboardDismissMode="on-drag"
        automaticallyAdjustKeyboardInsets
      >
        <View className="gap-1">
          <RunText runs={card.target} testID="fix-draft" />
        </View>

        <Section title="Why">
          <View className="flex-row flex-wrap gap-2">
            {FIX_REASONS.map((r) => {
              const on = reason === r;
              return (
                <Pressable
                  key={r}
                  testID={`reason-${r}`}
                  accessibilityRole="button"
                  accessibilityState={{ selected: on }}
                  onPress={() => setReason(on ? undefined : r)}
                  className={`rounded-full border px-4 py-2 ${on ? "bg-corrective border-corrective" : "border-border bg-card"}`}
                >
                  <Text className={on ? "text-corrective-foreground" : "text-foreground"}>
                    {reasonLabel(r)}
                  </Text>
                </Pressable>
              );
            })}
          </View>
        </Section>

        {rejecting ? null : (
          <Section title="Ready-made fixes">
            {read === "loading" || (read === "failed" && fixes.isFetching) ? (
              <ActivityIndicator />
            ) : null}
            {read === "away" ? (
              <Text testID="fix-away" className="text-muted-foreground">
                Fixes need a connection. You can still edit or reject.
              </Text>
            ) : null}
            {/* A failed or slow load offers Try again, hidden while it asks; the
                query never retries by itself (retry: false). */}
            {read === "failed" && !fixes.isFetching ? (
              <View className="items-start gap-2">
                <Text className="text-muted-foreground">
                  {tookTooLong(fixes.error)
                    ? t("The suggestions took too long. Try again, or edit or reject.")
                    : t("Fixes need a connection. You can still edit or reject.")}
                </Text>
                <RetryButton testID="fix-retry" size="base" onPress={() => void fixes.refetch()} />
              </View>
            ) : null}
            {fixes.data === null ? (
              <Text className="text-muted-foreground">This server offers no ready-made fixes.</Text>
            ) : null}
            {fixes.data && fixes.data.candidates.length === 0 ? (
              <Text className="text-muted-foreground">No ready-made fix for this text.</Text>
            ) : null}
            {fixes.data?.candidates.map((c) => (
              <Candidate
                key={c.id}
                card={card}
                candidate={c}
                onUse={() => onFix(card, c.runs, reasons)}
              />
            ))}
            {fixes.data?.notes.map((n, i) => (
              <Text key={i} className="text-muted-foreground text-sm">
                {n}
              </Text>
            ))}
            {fixes.data && !ai && online ? (
              <Pressable
                testID="fix-ask-ai"
                accessibilityRole="button"
                accessibilityHint="Uses AI credits."
                onPress={() => setAi(true)}
                className="gap-0.5"
              >
                <Text className="text-primary text-base">Suggest a rewrite</Text>
                <Text className="text-muted-foreground text-xs">Uses AI credits.</Text>
              </Pressable>
            ) : null}
          </Section>
        )}

        {rejecting ? null : (
          <Section title="Edit">
            {!editable(card.target) ? (
              <Text className="text-muted-foreground">
                This text has plural or select forms. Edit it on a computer.
              </Text>
            ) : segments === null ? (
              <Pressable
                testID="fix-start-edit"
                accessibilityRole="button"
                onPress={() => setSegments(toSegments(card.target))}
                className="border-border bg-card items-center rounded-xl border py-3"
              >
                <Text className="text-foreground text-base">Edit the translation</Text>
              </Pressable>
            ) : (
              <View className="gap-3">
                <RunEditor segments={segments} onChange={setSegments} />
                {edited ? (
                  <RunDiff before={card.target} after={edited} testID="fix-edit-diff" />
                ) : null}
                <Pressable
                  testID="fix-approve-edit"
                  accessibilityRole="button"
                  disabled={!edited || edited.length === 0}
                  onPress={() => edited && onFix(card, edited, reasons)}
                  className="bg-primary items-center rounded-2xl py-4 active:opacity-80"
                >
                  <Text className="text-primary-foreground text-base font-semibold">
                    Approve the correction
                  </Text>
                </Pressable>
              </View>
            )}
          </Section>
        )}

        <Section title="Reject">
          <TextInput
            testID="reject-note"
            className="bg-card border-border text-foreground rounded-xl border p-3 text-base"
            placeholder="Note for the next draft (optional)"
            value={note}
            onChangeText={setNote}
            maxLength={MAX_DECISION_NOTE}
            multiline
          />
          <Pressable
            testID="fix-reject"
            accessibilityRole="button"
            accessibilityState={{ disabled: reasons.length === 0 }}
            disabled={reasons.length === 0}
            onPress={() => onReject(card, reasons, note.trim())}
            className={`items-center rounded-2xl border py-4 ${rejecting ? "bg-reject border-reject" : "border-corrective"} ${reasons.length === 0 ? "opacity-40" : ""}`}
          >
            <Text
              className={`text-base font-semibold ${rejecting ? "text-reject-foreground" : "text-corrective"}`}
            >
              Reject and ask for a new draft
            </Text>
          </Pressable>
          {reasons.length === 0 ? (
            <Text className="text-muted-foreground text-sm">Choose a reason above to reject.</Text>
          ) : null}
        </Section>

        {rejecting ? (
          <Pressable
            testID="fix-instead"
            accessibilityRole="button"
            onPress={() => setMode("fix")}
            className="border-border bg-card items-center rounded-2xl border py-4 active:opacity-80"
          >
            <Text className="text-foreground text-base font-semibold">Fix it instead</Text>
            <Text className="text-muted-foreground px-4 text-center text-xs">
              A correction settles the text now. A rejection waits for a new draft.
            </Text>
          </Pressable>
        ) : null}
      </ScrollView>
    </SafeAreaView>
  );
}

function Candidate({
  card,
  candidate,
  onUse,
}: {
  card: DeckCard;
  candidate: FixCandidate;
  onUse: () => void;
}) {
  const serverDiff =
    candidate.diff && (candidate.diff.current.length > 0 || candidate.diff.prior.length > 0);
  return (
    <View
      testID={`candidate-${candidate.kind}`}
      className="bg-card border-border gap-3 rounded-xl border p-3"
    >
      <View className="gap-1">
        <Text className="text-muted-foreground text-sm">
          {candidate.label ?? fixKindLabel(candidate.kind)}
        </Text>
        {candidate.source ? (
          <Text className="text-muted-foreground text-sm">
            {t("The source was: {text}", { text: candidate.source })}
          </Text>
        ) : null}
      </View>
      {serverDiff && candidate.diff ? (
        <ServerDiff diff={candidate.diff} />
      ) : (
        <RunDiff before={card.target} after={candidate.runs} />
      )}
      <Pressable
        testID={`use-${candidate.id}`}
        accessibilityRole="button"
        onPress={onUse}
        className="bg-primary items-center rounded-xl py-3 active:opacity-80"
      >
        <Text className="text-primary-foreground font-semibold">Use this fix</Text>
      </Pressable>
    </View>
  );
}
