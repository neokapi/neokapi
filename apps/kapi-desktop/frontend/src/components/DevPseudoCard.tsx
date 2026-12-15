/**
 * Dev-only control panel for runtime pseudo-translation.
 *
 * Talks to `@neokapi/i18n-react/runtime/pseudo` via a dynamic import
 * so the accent maps never ship in production builds. Renders
 * nothing at all outside `import.meta.env.DEV`.
 *
 * State shape lives in localStorage under the same key the toggle in
 * `main.tsx` writes (`kapi.dev.pseudo`), so the console handle
 * (`window.kapi.pseudo(...)`) and this UI stay in sync across reloads.
 *
 * The whole panel is `translate="no"` — without that, the pseudo
 * transform would recursively accent the UI's own labels. The
 * neokapi-i18n plugin inherits that setting down the subtree (matching
 * the W3C `translate` attribute spec), so every descendant label is
 * exempt.
 */
import { useCallback, useEffect, useState } from "react";
import { FlaskConical } from "lucide-react";
import { Card, CardContent, Switch, Label, Input } from "@neokapi/ui-primitives";

type AlphabetName = "accented" | "wobbly" | "none";

interface PseudoConfig {
  prefix?: string;
  suffix?: string;
  expansion?: number;
  expansionChar?: string;
  alphabet?: AlphabetName;
}

const STORAGE_KEY = "kapi.dev.pseudo";
const DEFAULT_PREFIX = "\u2592 "; // ▒ + space
const DEFAULT_SUFFIX = " \u2592";
const DEFAULT_EXPANSION_CHAR = "\u00b7"; // ·

const SAMPLE_TEXT = "Sample translatable string";

type SetMode = (cfg: PseudoConfig | null) => void;
type Preview = (text: string, cfg: PseudoConfig) => string;

const ALPHABET_OPTIONS: ReadonlyArray<{
  value: AlphabetName;
  label: string;
  sample: string;
}> = [
  { value: "accented", label: "Accented (uniform)", sample: "Ĥéĺĺö ŵöŕĺḋ" },
  {
    value: "wobbly",
    label: "Wobbly (mixed tilt)",
    // "Hello world" rendered with the cycle italic→sans→script, so
    // each letter sits at a visibly different angle.
    sample:
      "\u{1D5A7}\u{1D4BE}\u{1D463}\u{1D5CA}\u{1D4C1} " +
      "\u{1D5C1}\u{1D4C1}\u{1D5BB}\u{1D4BE}\u{1D5BE}",
  },
  { value: "none", label: "None (plain)", sample: "Hello world" },
];

const EXPANSION_CHAR_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "\u00b7", label: "· Middle dot" },
  { value: "\u2022", label: "• Bullet" },
  { value: "\u2219", label: "∙ Bullet operator" },
  { value: "\u2003", label: "␣ Em space" },
  { value: "\u2009", label: "▪ Thin space" },
  { value: "\u2500", label: "─ Box line" },
  { value: "~", label: "~ Tilde" },
  { value: "-", label: "- Hyphen" },
  { value: "_", label: "_ Underscore" },
];

// Paired prefix/suffix presets. The dropdown selects a wrapper
// style; picking one updates both the prefix and suffix inputs.
// Custom values (anything not in the list) are preserved and shown
// as "Custom…" in the select.
const WRAPPER_OPTIONS: ReadonlyArray<{
  value: string;
  label: string;
  prefix: string;
  suffix: string;
}> = [
  { value: "shade", label: "▒ text ▒  Medium shade", prefix: "\u2592 ", suffix: " \u2592" },
  { value: "square", label: "[ text ]  Square brackets", prefix: "[", suffix: "]" },
  { value: "guillemets", label: "« text »  Guillemets", prefix: "\u00ab ", suffix: " \u00bb" },
  {
    value: "single-guillemets",
    label: "‹ text ›  Single guillemets",
    prefix: "\u2039 ",
    suffix: " \u203a",
  },
  { value: "angle", label: "⟨ text ⟩  Angle brackets", prefix: "\u27e8 ", suffix: " \u27e9" },
  { value: "double-angle", label: "⟪ text ⟫  Double angle", prefix: "\u27ea ", suffix: " \u27eb" },
  { value: "math", label: "⟦ text ⟧  White square", prefix: "\u27e6 ", suffix: " \u27e7" },
  { value: "corner", label: "「 text 」  Corner brackets", prefix: "\u300c", suffix: "\u300d" },
  {
    value: "lenticular",
    label: "【 text 】  Black lenticular",
    prefix: "\u3010",
    suffix: "\u3011",
  },
  { value: "pipes", label: "| text |  Pipes", prefix: "| ", suffix: " |" },
  { value: "none", label: "No wrapper (bare)", prefix: "", suffix: "" },
];

function resolveWrapperPreset(prefix: string, suffix: string): string {
  const match = WRAPPER_OPTIONS.find((w) => w.prefix === prefix && w.suffix === suffix);
  return match?.value ?? "__custom__";
}

function readStoredConfig(): PseudoConfig | null {
  if (typeof localStorage === "undefined") return null;
  const raw = localStorage.getItem(STORAGE_KEY);
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw) as PseudoConfig & { accent?: boolean };
    // Migrate older `accent: false` stored configs to `alphabet: "none"`.
    if (parsed.accent === false && !parsed.alphabet) parsed.alphabet = "none";
    delete parsed.accent;
    return parsed;
  } catch {
    localStorage.removeItem(STORAGE_KEY);
    return null;
  }
}

function persist(cfg: PseudoConfig | null): void {
  if (cfg === null) localStorage.removeItem(STORAGE_KEY);
  else localStorage.setItem(STORAGE_KEY, JSON.stringify(cfg));
}

export function DevPseudoCard() {
  // Production builds get nothing — both the UI and the runtime
  // pseudo module are stripped by the bundler. The controls live in their own
  // component so this build-time decision is made before any hook runs: a
  // component that returns early above its hooks calls a different number of
  // them per render, which is what the rule forbids.
  if (!import.meta.env.DEV) return null;
  return <DevPseudoControls />;
}

function DevPseudoControls() {
  const initial = readStoredConfig();
  const [enabled, setEnabled] = useState(initial !== null);
  const [prefix, setPrefix] = useState(initial?.prefix ?? DEFAULT_PREFIX);
  const [suffix, setSuffix] = useState(initial?.suffix ?? DEFAULT_SUFFIX);
  const [expansion, setExpansion] = useState(initial?.expansion ?? 0);
  const [expansionChar, setExpansionChar] = useState(
    initial?.expansionChar ?? DEFAULT_EXPANSION_CHAR,
  );
  const [alphabet, setAlphabet] = useState<AlphabetName>(initial?.alphabet ?? "accented");
  const [setMode, setSetMode] = useState<SetMode | null>(null);
  const [preview, setPreview] = useState<Preview | null>(null);

  // Dynamic import so the accent tables and the transform only
  // load in the dev bundle. Runs once per SettingsPage mount;
  // repeated mounts hit the module cache.
  useEffect(() => {
    let alive = true;
    void import("@neokapi/i18n-react/runtime/pseudo").then((mod) => {
      if (!alive) return;
      setSetMode(() => mod.setPseudoMode);
      setPreview(() => (text: string, cfg: PseudoConfig) => mod.pseudoTransform(text, cfg));
    });
    return () => {
      alive = false;
    };
  }, []);

  const apply = useCallback(
    (next: PseudoConfig | null) => {
      if (!setMode) return;
      setMode(next);
      persist(next);
    },
    [setMode],
  );

  // Push live updates whenever any of the tuning controls changes
  // AND pseudo is enabled. When disabled, we clear.
  useEffect(() => {
    if (!setMode) return;
    if (!enabled) {
      apply(null);
      return;
    }
    apply({ prefix, suffix, expansion, expansionChar, alphabet });
  }, [setMode, enabled, prefix, suffix, expansion, expansionChar, alphabet, apply]);

  // The preview runs the runtime's own transform, loaded with it, so it shows
  // exactly what the switch applies to the app.
  const previewSample =
    enabled && preview
      ? preview(SAMPLE_TEXT, { prefix, suffix, expansion, expansionChar, alphabet })
      : SAMPLE_TEXT;

  return (
    // translate="no" on the card root opts the whole subtree out of
    // runtime pseudo-translation. Inheritance is rock-solid: the
    // neokapi-i18n plugin walks self + ancestors and the nearest
    // explicit `translate` setting wins, matching the W3C spec. A
    // descendant can opt back in with `translate="yes"`.
    <Card translate="no">
      <CardContent className="space-y-4 p-4">
        <div className="flex items-start justify-between gap-4">
          <div>
            <div className="flex items-center gap-2 text-sm font-medium">
              <FlaskConical size={14} className="text-muted-foreground" />
              Runtime pseudo-translation
              <span className="rounded bg-muted px-1.5 py-0.5 text-[9px] uppercase tracking-wider text-muted-foreground">
                dev
              </span>
            </div>
            <p className="mt-1 text-[10px] text-muted-foreground">
              Applies pseudo to every translatable string on the fly, and works without a loaded
              catalog. Useful for checking layout expansion and spotting strings that bypass
              translation.
            </p>
          </div>
          <Switch
            checked={enabled}
            onCheckedChange={setEnabled}
            aria-label="Enable runtime pseudo"
          />
        </div>

        <div
          className={`space-y-4 transition-opacity ${
            enabled ? "opacity-100" : "pointer-events-none opacity-40"
          }`}
        >
          <div>
            <Label className="mb-1 block text-xs text-muted-foreground">Alphabet</Label>
            <select
              value={alphabet}
              disabled={!enabled}
              onChange={(e) => setAlphabet(e.target.value as AlphabetName)}
              className="h-8 w-full rounded-md border border-input bg-transparent px-2 text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {ALPHABET_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label} · {opt.sample}
                </option>
              ))}
            </select>
            <p className="mt-1 text-[10px] text-muted-foreground">
              Wobbly cycles italic (right slant) → sans (upright) → script (flowy) per letter so
              adjacent characters sit at different angles and weights.
            </p>
          </div>

          <div>
            <div className="mb-2 flex items-center justify-between">
              <Label className="text-xs text-muted-foreground">Expansion</Label>
              <span className="text-[10px] font-medium tabular-nums text-foreground">
                +{expansion}%
              </span>
            </div>
            <input
              type="range"
              min={0}
              max={100}
              step={5}
              value={expansion}
              disabled={!enabled}
              onChange={(e) => setExpansion(parseInt(e.target.value, 10))}
              className="w-full accent-primary"
              aria-label="Expansion percent"
            />
            <p className="mt-1 text-[10px] text-muted-foreground">
              Inserts a filler character between source characters so the added length shows up
              inside words, not just tacked on the end.
            </p>
          </div>

          <div>
            <Label className="mb-1 block text-xs text-muted-foreground">Expansion character</Label>
            <div className="flex gap-2">
              <select
                value={
                  EXPANSION_CHAR_OPTIONS.some((o) => o.value === expansionChar)
                    ? expansionChar
                    : "__custom__"
                }
                disabled={!enabled}
                onChange={(e) => {
                  if (e.target.value !== "__custom__") setExpansionChar(e.target.value);
                }}
                className="h-8 flex-1 rounded-md border border-input bg-transparent px-2 text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                {EXPANSION_CHAR_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
                <option value="__custom__">Custom…</option>
              </select>
              <Input
                value={expansionChar}
                onChange={(e) => setExpansionChar(e.target.value)}
                disabled={!enabled}
                className="w-20 text-center font-mono text-xs"
                aria-label="Expansion character override"
              />
            </div>
          </div>

          <div>
            <Label className="mb-1 block text-xs text-muted-foreground">Wrapper</Label>
            <select
              value={resolveWrapperPreset(prefix, suffix)}
              disabled={!enabled}
              onChange={(e) => {
                if (e.target.value === "__custom__") return;
                const preset = WRAPPER_OPTIONS.find((w) => w.value === e.target.value);
                if (preset) {
                  setPrefix(preset.prefix);
                  setSuffix(preset.suffix);
                }
              }}
              className="h-8 w-full rounded-md border border-input bg-transparent px-2 text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {WRAPPER_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
              <option value="__custom__">Custom…</option>
            </select>
            <p className="mt-1 text-[10px] text-muted-foreground">
              Paired brackets or markers around every pseudo-translated string. Pick a preset or
              edit prefix / suffix directly below for anything custom.
            </p>
          </div>

          <div className="grid grid-cols-2 gap-3">
            <div>
              <Label className="mb-1 block text-xs text-muted-foreground">Prefix</Label>
              <Input
                value={prefix}
                onChange={(e) => setPrefix(e.target.value)}
                disabled={!enabled}
                className="font-mono text-xs"
              />
            </div>
            <div>
              <Label className="mb-1 block text-xs text-muted-foreground">Suffix</Label>
              <Input
                value={suffix}
                onChange={(e) => setSuffix(e.target.value)}
                disabled={!enabled}
                className="font-mono text-xs"
              />
            </div>
          </div>

          <div>
            <Label className="mb-1 block text-xs text-muted-foreground">Preview</Label>
            <div className="rounded-md border border-border bg-muted/40 p-2 font-mono text-xs">
              {previewSample}
            </div>
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
