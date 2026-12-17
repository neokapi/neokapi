import { Card, Textarea } from "@neokapi/ui-primitives";
import { useEffect, useState } from "react";
import type { VoiceProfile } from "../voice/types";
import type { ContextScanCheckResult } from "../types/api";
import { VoiceScoreGauge } from "../voice/VoiceScoreGauge";
import { complianceBar } from "../voice/complianceBar";
import { VoiceFindingsList } from "../voice/VoiceFindingsList";
import { useCheckVoiceDraft } from "../hooks/useContextScanApi";
import { t } from "@neokapi/i18n-react/runtime";

export interface ContextScanLiveTesterProps {
  /** The draft under review — checks run against the current edits. */
  profile: VoiceProfile;
  /** Debounce before a check fires. Tests lower this. */
  debounceMs?: number;
}

/**
 * Deterministic live tester for a draft profile: paste sample copy and watch
 * the workspace's terms and the draft's patterns score it. The check is
 * stateless and costs no AI
 * credits, so it can run on every pause in typing.
 */
export function ContextScanLiveTester({ profile, debounceMs = 500 }: ContextScanLiveTesterProps) {
  const check = useCheckVoiceDraft();
  const { mutate } = check;
  const [text, setText] = useState("");
  const [result, setResult] = useState<ContextScanCheckResult | null>(null);

  useEffect(() => {
    if (!text.trim()) {
      setResult(null);
      return;
    }
    const timer = window.setTimeout(() => {
      mutate({ profile, text }, { onSuccess: (res) => setResult(res) });
    }, debounceMs);
    return () => window.clearTimeout(timer);
  }, [text, profile, debounceMs, mutate]);

  return (
    <Card data-testid="context-scan-live-tester" className="p-5 space-y-4">
      <div>
        <h2 className="text-sm font-semibold">Try it on your copy</h2>
        <p className="text-xs text-muted-foreground mt-1">
          Paste a sentence or two; the workspace&rsquo;s terms and the draft&rsquo;s patterns score
          it as you type. No AI credits are used.
        </p>
      </div>
      <Textarea
        value={text}
        onChange={(e: React.ChangeEvent<HTMLTextAreaElement>) => setText(e.target.value)}
        placeholder="e.g. Leverage our synergistic platform to unlock value…"
        rows={4}
        className="text-sm"
      />
      {result && (
        <div className="space-y-3">
          <div className="flex items-center gap-4">
            <VoiceScoreGauge score={result.score.overall} bar={complianceBar(profile)} size={72} />
            <p className="text-xs text-muted-foreground">
              {result.findings.length === 0
                ? "No rule violations in this sample."
                : t(
                    "{count, plural, one {# finding against the draft rules.} other {# findings against the draft rules.}}",
                    { count: result.findings.length },
                  )}
            </p>
          </div>
          {result.findings.length > 0 && <VoiceFindingsList findings={result.findings} scanned />}
        </div>
      )}
    </Card>
  );
}
