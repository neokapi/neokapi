import {
  Badge,
  Button,
  ChangeButton,
  Card,
  Checkbox,
  Input,
  Label,
  Switch,
} from "@neokapi/ui-primitives";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";
import { t } from "@neokapi/i18n-react/runtime";
import type { VoiceProfile, ToneProfile, StyleRules, VoiceExample } from "../voice/types";
import type {
  ContextScanApproveResult,
  ContextScanDraft,
  ContextScanFieldEvidence,
} from "../types/api";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { useProjects } from "../hooks/useProjectApi";
import { useWorkspacePermissions } from "../hooks/useWorkspacePermissions";
import { VoiceIsSuggested, whoDecidesTerms, whoDecidesVoices } from "../voice/VoiceDecision";
import { PersonalityTagPicker } from "../voice/PersonalityTagPicker";
import { ToneSpectrumSelector } from "../voice/ToneSpectrumSelector";
import { ExamplesEditor } from "../voice/ExamplesEditor";
import { VoicePreview } from "../voice/VoicePreview";
import {
  formalitySpectrum,
  emotionSpectrum,
  humorSpectrum,
  sentenceLengthSpectrum,
  povSpectrum,
  contractionsSpectrum,
} from "../voice/data/tone-spectrums";
import { ContextScanAxes } from "./ContextScanAxes";
import { ContextScanLiveTester } from "./ContextScanLiveTester";
import { scanAxes, scanTerms, scanVoice } from "./artefacts";
import { Loader2, Wand2 } from "../components/icons";

export interface ContextScanReviewProps {
  /** The scan being reviewed, which Approve applies. */
  scanId: string;
  draft: ContextScanDraft;
  /** Called with the stored profile after an approve, or null for one that is a suggestion. */
  onApproved: (profile: VoiceProfile | null) => void;
  /** Re-runs the scan with the same request. */
  onRegenerate?: () => void;
  /** Debounce for the live tester (ms). Tests lower it. */
  testerDebounceMs?: number;
}

/** Confidence badge + source attribution for one inferred field. */
function FieldEvidence({ evidence }: { evidence?: ContextScanFieldEvidence }) {
  if (!evidence) return null;
  const pct = Math.round(Math.max(0, Math.min(1, evidence.confidence)) * 100);
  const toneClass =
    pct >= 75
      ? "border-emerald-500/40 text-emerald-600 dark:text-emerald-400"
      : pct >= 45
        ? "border-warning/40 text-warning-ink"
        : "border-border text-muted-foreground";
  return (
    <div className="flex items-center gap-2 min-w-0">
      <Badge
        variant="outline"
        data-testid="context-scan-field-confidence"
        className={`shrink-0 text-[11px] tabular-nums ${toneClass}`}
      >
        {pct}% confidence
      </Badge>
      {evidence.source && (
        <span className="text-xs text-muted-foreground truncate" title={evidence.source}>
          {evidence.source}
        </span>
      )}
    </div>
  );
}

/**
 * The review-first surface for a completed context scan (epic 016): every
 * inferred field renders with confidence and source attribution and stays
 * editable; candidate terms start selected and are individually
 * deselectable (opt-out — the "N of M selected" count keeps the selection
 * explicit, and approved candidates enter curation as "proposed", never as
 * governed terms); a live tester scores sample copy against the current
 * edits. Nothing persists until Approve.
 */

/**
 * Decides whether there is anything to review, before any hook runs.
 *
 * A scan that read a corpus and proposed no voice is a real outcome — an empty
 * or unreadable corpus, most often. Saying so beats an editor full of blank
 * fields that looks like a loaded draft, and deciding here rather than inside
 * the editor means the editor can take a voice as a fact instead of inventing
 * defaults for tone, formality and the rest to satisfy its state hooks.
 */
export function ContextScanReview(props: ContextScanReviewProps) {
  const voice = scanVoice(props.draft);
  if (!voice) {
    return (
      <div data-testid="context-scan-review" className="space-y-2">
        <h2 className="text-sm font-semibold">Nothing to review</h2>
        <p className="text-xs text-muted-foreground">
          The scan finished but proposed no voice. That usually means the sources contained too
          little readable text. Add pasted text, pages, or files and scan again.
        </p>
      </div>
    );
  }
  return <ContextScanReviewEditor {...props} voice={voice} />;
}

function ContextScanReviewEditor({
  scanId,
  draft,
  voice,
  onApproved,
  onRegenerate,
  testerDebounceMs,
}: ContextScanReviewProps & { voice: NonNullable<ReturnType<typeof scanVoice>> }) {
  const api = useApi();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const termLocale = activeWorkspace?.languages?.[0] ?? "en";
  // The profile and terms are recorded in the workspace's projects, so the
  // server creates the first project when there is none.
  const { data: projects } = useProjects();
  const createsFirstProject = projects !== undefined && projects.length === 0;

  // The vocabulary is read by kind rather than by position, so a kind added
  // later cannot quietly become "the terms" here.
  const proposedProfile = voice.profile;
  const proposedTerms = useMemo(() => scanTerms(draft), [draft]);
  const proposedAxes = useMemo(() => scanAxes(draft), [draft]);

  const [name, setName] = useState(proposedProfile.name);
  const [description, setDescription] = useState(proposedProfile.description ?? "");
  const [tone, setTone] = useState<ToneProfile>(proposedProfile.tone);
  const [style, setStyle] = useState<StyleRules>(proposedProfile.style);
  const [examples, setExamples] = useState<VoiceExample[]>(proposedProfile.examples ?? []);
  const [selectedTerms, setSelectedTerms] = useState<Set<number>>(
    () => new Set(proposedTerms.map((_, i) => i)),
  );
  const [approving, setApproving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // What the approval left as suggestions, which the page says before it goes on.
  const [waiting, setWaiting] = useState<ContextScanApproveResult | null>(null);
  const { data: may } = useWorkspacePermissions();

  const evidence = voice.evidence?.fields ?? {};

  /** The draft as currently edited — fed to the live tester and to Approve. */
  const editedProfile = useMemo<VoiceProfile>(
    () => ({ ...proposedProfile, name, description, tone, style, examples }),
    [proposedProfile, name, description, tone, style, examples],
  );

  const toggleTerm = useCallback((index: number) => {
    setSelectedTerms((prev) => {
      const next = new Set(prev);
      if (next.has(index)) next.delete(index);
      else next.add(index);
      return next;
    });
  }, []);

  const handleApprove = useCallback(async () => {
    if (!name.trim() || approving) return;
    setApproving(true);
    setError(null);
    try {
      const result = await api.approveContextScan(ws, scanId, {
        profile: { name: name.trim(), description, tone, style, examples },
        locale: termLocale,
        // Candidates enter curation as "proposed": the server never creates a
        // term as preferred or forbidden from a scan.
        terms: proposedTerms
          .filter((_, i) => selectedTerms.has(i))
          .map((term) => ({ term: term.term, domain: term.domain, definition: term.definition })),
      });
      void queryClient.invalidateQueries({ queryKey: ["voice-profiles", ws] });
      void queryClient.invalidateQueries({ queryKey: ["concepts", ws] });
      if (result.project_created) {
        void queryClient.invalidateQueries({ queryKey: ["projects", ws] });
      }
      if (result.profile_action === "suggested" || result.concepts_suggested) {
        setWaiting(result);
        return;
      }
      onApproved(result.profile);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setApproving(false);
    }
  }, [
    api,
    queryClient,
    ws,
    scanId,
    name,
    description,
    tone,
    style,
    examples,
    proposedTerms,
    selectedTerms,
    termLocale,
    approving,
    onApproved,
  ]);

  if (waiting) {
    return (
      <div role="status" className="max-w-prose space-y-4 text-sm text-muted-foreground">
        {waiting.profile_action === "suggested" && (
          <p>
            {t("The voice is a suggestion now.")} {whoDecidesVoices()}
          </p>
        )}
        {!!waiting.concepts_suggested && (
          <p>
            {t("The terms are suggestions now.")} {whoDecidesTerms()}
          </p>
        )}
        <Button variant="outline" size="sm" onClick={() => onApproved(waiting.profile)}>
          {t("Continue")}
        </Button>
      </div>
    );
  }

  return (
    <div data-testid="context-scan-review" className="flex gap-6">
      <div className="flex-1 min-w-0 space-y-4">
        <ContextScanAxes axes={proposedAxes} />

        {/* Provenance */}
        <Card className="p-5 space-y-2">
          <h2 className="text-sm font-semibold">What the scan read</h2>
          <ul className="text-xs text-muted-foreground space-y-1">
            {draft.sources.map((s, i) => (
              // Two pages that differ only in their query have the same label.
              <li key={`${s.kind}-${s.label}-${i}`} className="flex items-center gap-2">
                <Badge variant="secondary" className="text-[10px] uppercase tracking-wide">
                  {s.kind}
                </Badge>
                <span className="truncate">{s.label}</span>
                <span className="tabular-nums shrink-0">{s.runes.toLocaleString()} characters</span>
              </li>
            ))}
          </ul>
          {draft.truncated && (
            <p className="text-xs text-muted-foreground">
              The sources exceeded the corpus cap, so the draft rests on a truncated sample.
            </p>
          )}
        </Card>

        {/* Identity */}
        <Card className="p-5 space-y-4">
          <h2 className="text-sm font-semibold">Profile</h2>
          <div className="space-y-2">
            <Label htmlFor="scan-profile-name">Name</Label>
            <Input
              id="scan-profile-name"
              value={name}
              onChange={(e: React.ChangeEvent<HTMLInputElement>) => setName(e.target.value)}
              placeholder="Name this voice"
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="scan-profile-desc">Description</Label>
            <Input
              id="scan-profile-desc"
              value={description}
              onChange={(e: React.ChangeEvent<HTMLInputElement>) => setDescription(e.target.value)}
              placeholder="Brief description of this voice profile"
            />
          </div>
        </Card>

        {/* Tone */}
        <Card className="p-5 space-y-5">
          <div className="flex items-start justify-between gap-3 flex-wrap">
            <h2 className="text-sm font-semibold">Tone</h2>
            <FieldEvidence evidence={evidence.tone} />
          </div>
          <PersonalityTagPicker
            tags={tone.personality ?? []}
            onChange={(personality) => setTone((prev) => ({ ...prev, personality }))}
          />
          <ToneSpectrumSelector
            label="Formality"
            options={formalitySpectrum}
            value={tone.formality}
            onChange={(formality) =>
              setTone((prev) => ({ ...prev, formality: formality as ToneProfile["formality"] }))
            }
          />
          <ToneSpectrumSelector
            label="Emotion"
            options={emotionSpectrum}
            value={tone.emotion}
            onChange={(emotion) =>
              setTone((prev) => ({ ...prev, emotion: emotion as ToneProfile["emotion"] }))
            }
          />
          <ToneSpectrumSelector
            label="Humor"
            options={humorSpectrum}
            value={tone.humor}
            onChange={(humor) =>
              setTone((prev) => ({ ...prev, humor: humor as ToneProfile["humor"] }))
            }
          />
        </Card>

        {/* Style */}
        <Card className="p-5 space-y-5">
          <div className="flex items-start justify-between gap-3 flex-wrap">
            <h2 className="text-sm font-semibold">Style</h2>
            <FieldEvidence evidence={evidence.style} />
          </div>
          <div className="flex items-center justify-between rounded-md border border-border/50 bg-muted/30 px-3 py-2.5">
            <div>
              <div className="text-sm font-medium">Active voice</div>
              <div className="text-xs text-muted-foreground">
                Prefer active voice over passive constructions
              </div>
            </div>
            <Switch
              checked={style.active_voice}
              onCheckedChange={(v: boolean) => setStyle((prev) => ({ ...prev, active_voice: v }))}
            />
          </div>
          <ToneSpectrumSelector
            label="Sentence length"
            options={sentenceLengthSpectrum}
            value={style.sentence_length}
            onChange={(v) =>
              setStyle((prev) => ({
                ...prev,
                sentence_length: v as StyleRules["sentence_length"],
              }))
            }
          />
          <ToneSpectrumSelector
            label="Point of view"
            options={povSpectrum}
            value={style.person_pov}
            onChange={(v) =>
              setStyle((prev) => ({ ...prev, person_pov: v as StyleRules["person_pov"] }))
            }
          />
          <ToneSpectrumSelector
            label="Contractions"
            options={contractionsSpectrum}
            value={style.contractions}
            onChange={(v) =>
              setStyle((prev) => ({ ...prev, contractions: v as StyleRules["contractions"] }))
            }
          />
        </Card>

        {/* Examples */}
        <Card className="p-5 space-y-4">
          <div className="flex items-start justify-between gap-3 flex-wrap">
            <h2 className="text-sm font-semibold">Examples</h2>
            <FieldEvidence evidence={evidence.examples} />
          </div>
          <ExamplesEditor examples={examples} onChange={setExamples} />
        </Card>

        {/* Candidate terms */}
        {proposedTerms.length > 0 && (
          <Card className="p-5 space-y-3">
            <div>
              <h2 className="text-sm font-semibold">Candidate terms</h2>
              <p className="text-xs text-muted-foreground mt-1">
                Terms the scan found in your material. Checked terms are created as concepts when
                you approve: {selectedTerms.size} of {proposedTerms.length} selected.
              </p>
            </div>
            <ul className="divide-y divide-border/50">
              {proposedTerms.map((term, i) => (
                <li
                  key={`${term.term}-${i}`}
                  data-testid="context-scan-term-row"
                  className="flex items-start gap-3 py-2.5"
                >
                  <Checkbox
                    aria-label={`Include ${term.term}`}
                    checked={selectedTerms.has(i)}
                    onCheckedChange={() => toggleTerm(i)}
                    className="mt-0.5"
                  />
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="text-sm font-medium">{term.term}</span>
                      {term.domain && (
                        <Badge variant="secondary" className="text-[10px]">
                          {term.domain}
                        </Badge>
                      )}
                    </div>
                    {term.definition && (
                      <p className="text-xs text-muted-foreground mt-0.5">{term.definition}</p>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          </Card>
        )}

        {createsFirstProject && (
          <p data-testid="context-scan-first-project" className="text-sm text-muted-foreground">
            This workspace has no project yet. Approving creates its first project, named for the
            workspace, and puts the profile and the terms in it.
          </p>
        )}

        {may?.suggests_voices && <VoiceIsSuggested />}

        {error && (
          <div className="rounded-md border border-destructive/30 bg-destructive/5 px-3 py-2 text-sm text-destructive">
            {error}
          </div>
        )}

        {/* Actions */}
        <div className="flex items-center justify-between gap-3">
          <div>
            {onRegenerate && (
              <ChangeButton variant="outline" onClick={onRegenerate} disabled={approving}>
                <Wand2 className="w-3.5 h-3.5 mr-1.5" /> Regenerate
              </ChangeButton>
            )}
          </div>
          <ChangeButton
            data-testid="context-scan-approve"
            onClick={handleApprove}
            disabled={!name.trim() || approving}
          >
            {approving ? (
              <>
                <Loader2 className="w-4 h-4 mr-1.5 animate-spin" /> Creating…
              </>
            ) : may?.suggests_voices ? (
              t("Suggest the profile")
            ) : (
              "Approve and create profile"
            )}
          </ChangeButton>
        </div>
      </div>

      {/* Right rail: preview + live tester */}
      <div className="hidden lg:block w-80 shrink-0">
        <div className="sticky top-6 space-y-4">
          <VoicePreview tone={tone} style={style} />
          <ContextScanLiveTester profile={editedProfile} debounceMs={testerDebounceMs} />
        </div>
      </div>
    </div>
  );
}
