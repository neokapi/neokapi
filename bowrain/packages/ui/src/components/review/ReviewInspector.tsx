import type { ReactNode } from "react";
import {
  Button,
  HistoryCard,
  JudgementCard,
  LocaleLabel,
  NeighbourhoodCard,
  PointCard,
  ProvenanceCard,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  StatusBadge,
  cn,
} from "@neokapi/ui-primitives";
import { BlockInspector } from "@neokapi/ui-primitives/preview";
import type { ContentNode } from "@neokapi/ui-primitives/preview";
import type { BlockInfo, BlockTermMatch, CheckIssue, ReviewContext } from "../../types/api";
import {
  CollapsedTargetCell,
  getBlockStatus,
  getTargetText,
  sourceRuns,
  targetRuns,
} from "@neokapi/editor";
import { UnifiedTargetEditor, type UnifiedSaveResult } from "../UnifiedTargetEditor";
import { findingViews, latestNote, matchSaveResult, termHitViews } from "./reviewContext";
import { Check, Pencil, X } from "../icons";

export interface ReviewInspectorProps {
  /** The block under review; null closes the panel. */
  block: BlockInfo | null;
  /** The projected content node for `block` — source runs, targets, overlays. */
  node: ContentNode | null;
  /** The item the block belongs to, shown as the panel's subject. */
  itemName: string;
  /** The locale being reviewed. */
  locale: string;
  /** The workspace's own name for `locale`, when it has one. */
  localeDisplayName?: string;
  /** Check findings for this block from the file's last check run. */
  issues: CheckIssue[];
  /** Term hits over this block's source, loaded when the panel opens. */
  terms: BlockTermMatch[];
  /** The term lookup is still in flight. */
  termsLoading?: boolean;
  /**
   * The context the server resolved for this block: the content-memory match
   * with its wording, the last decision and its note, the target's origin, and
   * the findings behind its voice score. Null until it lands.
   */
  context?: ReviewContext | null;
  /** The target editor is open. */
  editing: boolean;
  /** A review decision or a batch is in flight — decisions are held. */
  busy?: boolean;
  /**
   * Whether the viewer may decide this language. Approving and signing off both
   * need the `review` permission, which a translator does not hold. Defaults to
   * true.
   */
  canApprove?: boolean;
  /** The block is in the batch the bulk actions will carry. */
  marked: boolean;
  onClose: () => void;
  onApprove: () => void;
  /** Reject the target: it drops to draft and re-enters the work queue. */
  onReject: () => void;
  onEditToggle: () => void;
  onSaveEdit: (result: UnifiedSaveResult) => void | Promise<void>;
  onCancelEdit: () => void;
  onToggleMark: () => void;
  /**
   * The prompt for a change on this block that the change service held: a
   * translation that moved, or a save a check refused. It sits above the
   * target, where the decision was made.
   */
  prompt?: ReactNode;
}

/**
 * ReviewInspector is the review surface's slide-in detail: the document stays
 * the surface, and one block's particulars — its run sequence, every overlay
 * interpreting it, its check findings and term hits, and the decision itself —
 * arrive beside it rather than replacing it.
 *
 * The content-model view is the shared kit's BlockInspector, so a block reads
 * here exactly as it reads in the desktop app's preview. Everything below it is
 * the review act: edit the target, approve, reject, or hold the
 * block for the batch.
 */
export function ReviewInspector({
  block,
  node,
  itemName,
  locale,
  localeDisplayName,
  issues,
  terms,
  termsLoading,
  context = null,
  editing,
  busy,
  canApprove = true,
  marked,
  onClose,
  onApprove,
  onReject,
  onEditToggle,
  onSaveEdit,
  onCancelEdit,
  onToggleMark,
  prompt,
}: ReviewInspectorProps) {
  const status = block ? getBlockStatus(block, locale) : "not-started";
  // An empty translation is nothing to approve (the server 422s it) and nothing
  // to reject (clearing it is a server-side no-op).
  const hasTarget = block ? getTargetText(block, locale).trim().length > 0 : false;

  return (
    // Non-modal on purpose: the document is the surface, so it stays readable
    // and clickable with the inspector open — the reader moves to the next
    // block by reading on, and the panel follows.
    <Sheet open={!!block} onOpenChange={(open) => !open && onClose()} modal={false}>
      <SheetContent
        side="right"
        className="gap-3 data-[side=right]:w-full data-[side=right]:sm:w-3/4 data-[side=right]:sm:max-w-none data-[side=right]:lg:w-[42rem]"
        data-testid="review-inspector"
        // Reading on is not dismissing: a click inside the document moves the
        // inspector rather than closing it, and answering a dialog opened over
        // it leaves it open. Anywhere else still dismisses.
        onInteractOutside={(e) => {
          const target = e.target as HTMLElement | null;
          if (
            target?.closest('[data-testid="review-document"]') ||
            target?.closest('[data-slot="dialog-content"]')
          ) {
            e.preventDefault();
          }
        }}
      >
        <SheetHeader className="pb-0">
          <SheetTitle className="flex flex-wrap items-center gap-2 text-sm">
            <span className="truncate font-mono" translate="no">
              {block?.id}
            </span>
            <StatusBadge
              ladder="content"
              status={status}
              compact
              data-testid={block ? `review-status-${block.id}` : undefined}
            />
          </SheetTitle>
          <SheetDescription className="flex flex-wrap items-center gap-1.5">
            <span className="truncate">{itemName}</span>
            <span aria-hidden>·</span>
            <LocaleLabel
              locale={locale}
              displayName={localeDisplayName}
              data-testid="inspector-language"
            />
          </SheetDescription>
        </SheetHeader>

        <div className="min-h-0 flex-1 space-y-4 overflow-auto px-4 pb-4">
          {/* The content model, collapsed to a one-liner: the sections below say
              what a reviewer acts on, and this expands to what the block
              actually holds — runs, every target, and the overlays behind the
              marks in the document. */}
          {node && <BlockInspector node={node} />}

          {prompt}

          {/* Target — read as rendered, or opened for correction. */}
          <section className="space-y-2">
            <div className="flex items-center justify-between">
              <LocaleLabel
                locale={locale}
                displayName={localeDisplayName}
                className="text-xs font-medium text-muted-foreground"
                data-testid="inspector-target-language"
              />
              {!editing && block && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="h-6 px-2 text-xs"
                  onClick={onEditToggle}
                  data-testid="inspector-edit"
                >
                  <Pencil className="mr-1 h-3 w-3" /> Edit
                  <kbd className="ml-1.5 rounded border border-border px-1 text-[10px]">E</kbd>
                </Button>
              )}
            </div>
            {block && editing ? (
              <div
                className="rounded-lg border border-primary/40 bg-card p-2"
                data-testid="inspector-editor"
              >
                <UnifiedTargetEditor
                  block={block}
                  locale={locale}
                  onSave={onSaveEdit}
                  onCancel={onCancelEdit}
                  compact
                />
              </div>
            ) : (
              block && (
                <div className="rounded-lg border border-border bg-card p-3 text-sm leading-relaxed">
                  {hasTarget ? (
                    <CollapsedTargetCell
                      block={block}
                      locale={locale}
                      testId={`review-target-${block.id}`}
                    />
                  ) : (
                    <span className="text-muted-foreground">
                      No translation yet for this locale.
                    </span>
                  )}
                </div>
              )
            )}
          </section>

          {/* What governs this point: the same rail the queue draws, fed the
              term hits this surface already looked up, the ones behind the
              inline marks in the document, so the rail and the marks cannot
              disagree. */}
          <div data-testid="inspector-point">
            <PointCard
              point={context?.point}
              termHits={termHitViews(terms)}
              termHitsLoading={termsLoading}
              voiceScore={context?.voice_score}
              voiceBar={context?.voice_bar}
              loading={!context}
            />
          </div>

          {/* The units this one sits between. The document around the panel
              shows them, and the layer says how many there are and lets a
              reader who has scrolled away read them here. */}
          <NeighbourhoodCard
            neighbourhood={context?.neighbourhood}
            loading={!context}
            unitKey={block?.id}
            unit={
              block
                ? { key: block.id, source: sourceRuns(block), target: targetRuns(block, locale) }
                : undefined
            }
            unitSource={block?.source}
            unitTarget={block ? getTargetText(block, locale) : undefined}
            locale={locale}
            testId="inspector-neighbourhood"
            defaultOpen={false}
          />

          {/* Findings: the check results and the findings behind the block's
              voice score, read as one list. A positioned finding is already
              marked in the document; each says what it was raised against and
              what to say instead. */}
          <JudgementCard
            findings={findingViews(issues, context?.judgement.findings ?? [])}
            aiScore={context?.judgement.ai_score}
            aiModel={context?.judgement.ai_model}
            aiFindings={context?.judgement.ai_findings}
            testId="inspector-check"
          />

          {/* Content memory: the wording the corpus already blessed for this
              source. The bulk pass writes these; the reviewer reads them. */}
          <HistoryCard
            history={context?.history}
            loading={!context}
            locale={locale}
            testId="inspector-memory"
            onUseMatch={
              context?.history.match && block && !editing
                ? () => {
                    const match = context.history.match;
                    if (match) void onSaveEdit(matchSaveResult(match));
                  }
                : undefined
            }
          />

          {/* Provenance: how this target was produced, and what was last
              decided about it. */}
          <ProvenanceCard
            provenance={context?.provenance}
            note={context ? latestNote(context.notes) : undefined}
            testId="inspector-provenance"
          />
        </div>

        {/* Decision bar: batching and the key hints on the leading edge, the
            decision on the trailing edge with Approve last, as a dialog puts
            its confirming action last (packages/ui/docs/page-patterns.md). */}
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-border px-4 py-2.5">
          <Button
            size="sm"
            variant={marked ? "default" : "outline"}
            onClick={onToggleMark}
            data-testid={block ? `review-mark-${block.id}` : undefined}
            aria-pressed={marked}
          >
            {marked ? "In batch" : "Add to batch"}
            <kbd
              className={cn(
                "ml-1.5 rounded px-1 text-[10px]",
                marked ? "bg-white/20" : "border border-border",
              )}
            >
              M
            </kbd>
          </Button>
          <span
            className="hidden items-center gap-3 text-[11px] text-muted-foreground sm:flex"
            aria-hidden
          >
            <span>
              <kbd className="rounded border border-border px-1">A</kbd> approve
            </span>
            <span>
              <kbd className="rounded border border-border px-1">R</kbd> reject
            </span>
          </span>
          <div className="ml-auto flex items-center gap-6">
            <Button
              size="sm"
              variant="destructive"
              onClick={onReject}
              disabled={busy || !hasTarget}
              data-testid={block ? `reject-${block.id}` : undefined}
            >
              <X className="mr-1 h-4 w-4" /> Reject
            </Button>
            <Button
              size="sm"
              variant="success"
              onClick={onApprove}
              disabled={busy || status === "established" || !hasTarget || !canApprove}
              title={
                canApprove ? undefined : "Approving needs the review permission for this language"
              }
              data-testid={block ? `approve-${block.id}` : undefined}
            >
              <Check className="mr-1 h-4 w-4" /> Approve
            </Button>
          </div>
        </div>
      </SheetContent>
    </Sheet>
  );
}
