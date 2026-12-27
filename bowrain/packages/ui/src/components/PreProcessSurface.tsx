import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@neokapi/ui-primitives";
import { One, Other, Plural, t } from "@neokapi/i18n-react/runtime";
import { useState, useCallback, useEffect } from "react";
import { ErrorNotice } from "../errors";
import type { ProjectInfo, TranslationStats } from "../types/api";
import { useEditorApi } from "../hooks/useEditorApi";
import { useLocales } from "../hooks/useLocales";
import { Languages, Wand2, Sparkles, Loader2 } from "./icons";

interface PreProcessSurfaceProps {
  project: ProjectInfo;
  fileName: string;
  onBack: () => void;
  /** Optional slot for the cross-surface switcher (Pre-process/Translate/Review). */
  surfaceTabs?: React.ReactNode;
}

type OpKey = "pseudo" | "memory" | "ai";

/**
 * PreProcessSurface fills the texts of one document that have no translation in
 * a language: with stand-in text (pseudo-translate), or with approved wording
 * recycled from the content memory. A text that has a translation is left
 * alone. A third card points to where drafting with AI starts.
 */
export function PreProcessSurface({
  project,
  fileName,
  onBack: _onBack,
  surfaceTabs,
}: PreProcessSurfaceProps) {
  const [targetLocale, setTargetLocale] = useState(project.target_languages[0] || "");
  const [running, setRunning] = useState<OpKey | null>(null);
  const [error, setError] = useState<{ title: string; cause?: unknown } | null>(null);
  const [results, setResults] = useState<Partial<Record<OpKey, TranslationStats>>>({});
  const [blockTotal, setBlockTotal] = useState<number | null>(null);

  const { getDisplayName } = useLocales();
  const api = useEditorApi();

  // The file's translatable size is a count query — the surface reports the
  // number, so it asks for the number.
  useEffect(() => {
    let cancelled = false;
    api
      .getBlockCounts(project.id, fileName)
      .then((counts) => {
        if (!cancelled) setBlockTotal(counts.translatable);
      })
      .catch(() => {
        if (!cancelled) setBlockTotal(null);
      });
    return () => {
      cancelled = true;
    };
  }, [api, project.id, fileName]);

  const runPseudo = useCallback(async () => {
    setRunning("pseudo");
    setError(null);
    try {
      const stats = await api.pseudoTranslateFile(project.id, fileName, targetLocale);
      setResults((prev) => ({ ...prev, pseudo: stats }));
    } catch (e) {
      setError({ title: "Couldn't pseudo-translate the file", cause: e });
    } finally {
      setRunning(null);
    }
  }, [api, project.id, fileName, targetLocale]);

  const runMemory = useCallback(async () => {
    setRunning("memory");
    setError(null);
    try {
      const stats = await api.memoryTranslateFile(project.id, fileName, targetLocale);
      setResults((prev) => ({ ...prev, memory: stats }));
    } catch (e) {
      setError({ title: "Couldn't recycle from the content memory", cause: e });
    } finally {
      setRunning(null);
    }
  }, [api, project.id, fileName, targetLocale]);

  const resultLine = (stats?: TranslationStats) =>
    stats ? (
      <span className="text-xs text-success" data-testid="preprocess-result">
        <Plural count={stats.filled_blocks}>
          <One>Filled {stats.filled_blocks} text.</One>
          <Other>Filled {stats.filled_blocks} texts.</Other>
        </Plural>{" "}
        {stats.kept_blocks > 0 && (
          <Plural count={stats.kept_blocks}>
            <One>{stats.kept_blocks} already had a translation.</One>
            <Other>{stats.kept_blocks} already had a translation.</Other>
          </Plural>
        )}
      </span>
    ) : null;

  const ops: {
    key: OpKey;
    title: string;
    desc: string;
    icon: React.ReactNode;
    run?: () => void;
    cta?: string;
  }[] = [
    {
      key: "pseudo",
      title: t("Pseudo-translate"),
      desc: t(
        "Fills each text that has no translation with accented, longer stand-in text. It shows where a layout breaks before you translate.",
      ),
      icon: <Wand2 className="w-4 h-4" />,
      run: runPseudo,
      cta: t("Run pseudo-translate"),
    },
    {
      key: "memory",
      title: t("Bulk recycle"),
      desc: t(
        "Fills each text that has no translation when the content memory has an approved one for the same words. You get drafts to review.",
      ),
      icon: <Languages className="w-4 h-4" />,
      run: runMemory,
      cta: t("Recycle from memory"),
    },
    {
      key: "ai",
      title: t("Draft with AI"),
      desc: t("Select Run now on the project's Home. It drafts the texts of the whole project."),
      icon: <Sparkles className="w-4 h-4" />,
    },
  ];

  return (
    <div className="flex flex-col flex-1 min-h-0 overflow-auto" data-testid="preprocess-surface">
      {/* Header */}
      <div className="flex items-center gap-3 mb-4">
        {surfaceTabs}
        <span className="text-base font-semibold flex-1 truncate">Pre-process · {fileName}</span>
        <Select value={targetLocale} onValueChange={setTargetLocale}>
          <SelectTrigger className="w-[180px]" data-testid="locale-selector">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {project.target_languages.map((l) => (
              <SelectItem key={l} value={l}>
                {getDisplayName(l)} ({l})
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>

      <p className="text-sm text-muted-foreground mb-4 max-w-2xl">
        These actions fill this document only. A text that has a translation is left alone.
        {blockTotal !== null && (
          <>
            {" "}
            <Plural count={blockTotal}>
              <One>The document has {blockTotal} text.</One>
              <Other>The document has {blockTotal} texts.</Other>
            </Plural>
          </>
        )}
      </p>

      {error && (
        <ErrorNotice
          title={error.title}
          error={error.cause}
          variant="inline"
          className="mb-3 max-w-2xl"
        />
      )}

      <div className="grid gap-3 max-w-2xl">
        {ops.map((op) => (
          <Card key={op.key} data-testid={`preprocess-${op.key}`}>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                {op.icon}
                {op.title}
              </CardTitle>
              <CardDescription>{op.desc}</CardDescription>
            </CardHeader>
            {op.run && (
              <CardContent className="flex items-center gap-3">
                <Button
                  size="sm"
                  onClick={op.run}
                  disabled={running !== null}
                  data-testid={`preprocess-run-${op.key}`}
                >
                  {running === op.key ? (
                    <>
                      <Loader2 className="w-3.5 h-3.5 mr-1 animate-spin" /> Running…
                    </>
                  ) : (
                    op.cta
                  )}
                </Button>
                {resultLine(results[op.key])}
              </CardContent>
            )}
          </Card>
        ))}
      </div>
    </div>
  );
}
