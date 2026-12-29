// One page of a language's deck over the window (components/PageSections.tsx).
// Decisions go through the same queue as the deck's, so Undo, offline sending
// and Reviewed treat them alike.
import type { DeckCard, FixReason, ProjectScope } from "@neokapi/bowrain-client";
import type { Run } from "@neokapi/kapi-format";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import * as Crypto from "expo-crypto";
import * as Haptics from "expo-haptics";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useCallback, useMemo, useState } from "react";

import { DecisionNotices } from "../../../components/DecisionNotices";
import { FixSheet } from "../../../components/FixSheet";
import { PageSections } from "../../../components/PageSections";
import { ReadOnlyNote } from "../../../components/ReadOnly";
import { SafeAreaView } from "../../../components/SafeArea";
import { UndoSnackbar } from "../../../components/UndoSnackbar";
import { useAuth } from "../../../lib/auth";
import {
  hidesCard,
  holdDecision,
  lastDecision,
  planUndo,
  readStanding,
  undoDecision,
  useDecisionLog,
  WITHDRAW_KEY,
  type DecisionKind,
  type WithdrawVars,
} from "../../../lib/decisions";
import { useOnline } from "../../../lib/online";
import { canUndoIn, useReadOnly } from "../../../lib/readOnly";

export default function PageScreen() {
  const { ws, project, locale, block, kind, title, collection } = useLocalSearchParams<{
    ws: string;
    project: string;
    locale: string;
    block: string;
    kind: "component" | "document";
    title: string;
    collection?: string;
  }>();
  const { client } = useAuth();
  const qc = useQueryClient();
  const online = useOnline();
  const readOnly = useReadOnly(ws);
  const scope: ProjectScope = useMemo(() => ({ workspace: ws, project }), [ws, project]);
  const load = useCallback(
    (c: DeckCard, signal?: AbortSignal) =>
      client.with({ signal }).reviewContainer(scope, c.blockId, c.locale),
    [client, scope],
  );
  const log = useDecisionLog();
  const inPage = useCallback(
    (e: (typeof log)[number]) =>
      e.vars.scope.workspace === ws &&
      e.vars.scope.project === project &&
      e.vars.card.locale === locale,
    [ws, project, locale],
  );
  const decided = useMemo(
    () => new Set(log.filter((e) => inPage(e) && hidesCard(e)).map((e) => e.vars.card.blockId)),
    [log, inPage],
  );
  const last = lastDecision(log, inPage);
  const withdraw = useMutation<unknown, unknown, WithdrawVars>({ mutationKey: WITHDRAW_KEY });
  const onUndo = () => {
    if (!last || !canUndoIn(readOnly, planUndo(qc, last))) return;
    undoDecision(qc, last.vars.id, (v) => withdraw.mutate(v));
    void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light);
  };

  const record = useCallback(
    (
      c: DeckCard,
      k: DecisionKind,
      extra: { runs?: Run[]; reasons?: FixReason[]; note?: string } = {},
    ) => {
      holdDecision(qc, {
        id: Crypto.randomUUID(),
        scope,
        card: c,
        kind: k,
        madeAt: Date.now(),
        ...extra,
      });
      if (k === "approve") void Haptics.notificationAsync(Haptics.NotificationFeedbackType.Success);
      else void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Medium);
    },
    [qc, scope],
  );
  const [fixing, setFixing] = useState<DeckCard | null>(null);

  return (
    <SafeAreaView className="bg-background flex-1" edges={["bottom", "left", "right"]}>
      <Stack.Screen options={title ? { title } : {}} />
      <DecisionNotices
        scope={scope}
        locale={locale}
        loadStanding={(v, signal) => readStanding(client.with({ signal }), v)}
        onSave={(c, runs, reasons) => record(c, "fix", { runs, reasons })}
      />
      <PageSections
        page={{ firstBlockId: block, kind, collectionId: collection ?? "" }}
        scope={scope}
        locale={locale}
        load={load}
        decided={decided}
        readOnly={readOnly !== undefined}
        onApprove={(c) => record(c, "approve")}
        onFix={(c) => setFixing(c)}
        onBack={() => router.back()}
        loadIndex={(collectionId, signal) =>
          client.with({ signal }).storyIndex(scope, collectionId)
        }
        loadConcept={(conceptId, signal) =>
          client.with({ signal }).concept(scope.workspace, conceptId)
        }
      />
      {readOnly ? <ReadOnlyNote readOnly={readOnly} /> : null}
      {last?.phase === "held" ? (
        <UndoSnackbar entry={last} online={online} onUndo={onUndo} />
      ) : null}
      <FixSheet
        card={fixing}
        mode="fix"
        loadFixes={(c, reason, ai, signal) =>
          client.with({ signal }).fixCandidates(scope, c, { reason, ai })
        }
        onClose={() => setFixing(null)}
        onFix={(c, runs, reasons) => {
          record(c, "fix", { runs, reasons });
          setFixing(null);
        }}
        onReject={(c, reasons, note) => {
          record(c, "reject", { reasons, note: note || undefined });
          setFixing(null);
        }}
      />
    </SafeAreaView>
  );
}
