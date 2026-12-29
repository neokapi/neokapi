import {
  Button,
  Card,
  Label,
  LocaleLabel,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Switch,
  Textarea,
} from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import type { LocaleOverride, Pattern, StyleRules } from "./types";
import { LocaleSelect } from "../components/LocaleSelect";
import { Trash2 } from "../components/icons";
import { PatternListEditor } from "./PatternListEditor";

interface LanguagesEditorProps {
  locales: Record<string, LocaleOverride>;
  onChange: (locales: Record<string, LocaleOverride>) => void;
  /** The voice's own style, which applies where a language sets nothing. */
  style: StyleRules;
}

/** Edits what a voice sets for a language, in place of its own values. */
export function LanguagesEditor({ locales, onChange, style }: LanguagesEditorProps) {
  const codes = Object.keys(locales);
  return (
    <div className="space-y-4">
      <div>
        <Label>Languages</Label>
        <p className="text-xs text-muted-foreground mt-0.5">
          What is different in a language. The rest of the voice applies in every language.
        </p>
      </div>
      <LocaleSelect
        key={codes.length}
        value=""
        onChange={(code) => {
          if (code && !locales[code]) onChange({ ...locales, [code]: {} });
        }}
        placeholder={t("Add a language")}
        data-testid="voice-add-language"
      />
      {codes.length === 0 && (
        <p className="text-xs text-muted-foreground">The voice is the same in every language.</p>
      )}
      {codes.map((code) => (
        <LanguageCard
          key={code}
          code={code}
          value={locales[code]}
          style={style}
          onRemove={() => {
            const next = { ...locales };
            delete next[code];
            onChange(next);
          }}
          onUpdate={(patch) => onChange({ ...locales, [code]: { ...locales[code], ...patch } })}
        />
      ))}
    </div>
  );
}

interface LanguageCardProps {
  code: string;
  value: LocaleOverride;
  style: StyleRules;
  onRemove: () => void;
  onUpdate: (patch: LocaleOverride) => void;
}

function LanguageCard({ code, value, style, onRemove, onUpdate }: LanguageCardProps) {
  return (
    <Card className="p-4 space-y-4" data-testid={`voice-language-${code}`}>
      <div className="flex items-center justify-between">
        <LocaleLabel locale={code} className="text-sm font-semibold" />
        <Button variant="ghost" size="icon" onClick={onRemove} aria-label={t("Remove")}>
          <Trash2 className="w-3.5 h-3.5" />
        </Button>
      </div>
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-3">
        <ValueSelect
          label={t("Formality")}
          value={value.formality}
          options={{
            casual: t("Casual"),
            neutral: t("Neutral"),
            formal: t("Formal"),
            technical: t("Technical"),
          }}
          onChange={(formality) => onUpdate({ formality })}
        />
        <ValueSelect
          label={t("Humor")}
          value={value.humor}
          options={{ none: t("None"), light: t("Light"), frequent: t("Frequent") }}
          onChange={(humor) => onUpdate({ humor })}
        />
        <ValueSelect
          label={t("Point of view")}
          value={value.person_pov}
          options={{ first_plural: t("We"), second: t("You"), third: t("They") }}
          onChange={(person_pov) => onUpdate({ person_pov })}
        />
        <ValueSelect
          label={t("Sentence length")}
          value={value.sentence_length}
          options={{ short: t("Short"), medium: t("Medium"), varied: t("Varied") }}
          onChange={(sentence_length) => onUpdate({ sentence_length })}
        />
        <ValueSelect
          label={t("Contractions")}
          value={value.contractions}
          options={{ always: t("Always"), sometimes: t("Sometimes"), never: t("Never") }}
          onChange={(contractions) => onUpdate({ contractions })}
        />
        <ValueSelect
          label={t("Active voice")}
          value={value.active_voice === undefined ? undefined : String(value.active_voice)}
          options={{ true: t("Preferred"), false: t("Not preferred") }}
          onChange={(v) => onUpdate({ active_voice: v === undefined ? undefined : v === "true" })}
        />
      </div>
      <div className="space-y-1">
        <Label className="text-xs" htmlFor={`voice-notes-${code}`}>
          What readers expect
        </Label>
        <Textarea
          id={`voice-notes-${code}`}
          rows={2}
          value={value.cultural_notes ?? ""}
          onChange={(e: React.ChangeEvent<HTMLTextAreaElement>) =>
            onUpdate({ cultural_notes: e.target.value })
          }
        />
      </div>
      <LanguagePatterns
        label={t("Prohibited Patterns")}
        own={value.prohibited_patterns}
        voice={style.prohibited_patterns}
        onChange={(prohibited_patterns) => onUpdate({ prohibited_patterns })}
      />
      <LanguagePatterns
        label={t("Required Patterns")}
        own={value.required_patterns}
        voice={style.required_patterns}
        onChange={(required_patterns) => onUpdate({ required_patterns })}
      />
    </Card>
  );
}

interface LanguagePatternsProps {
  label: string;
  /** The list of the language. An empty one turns the voice's list off there. */
  own?: Pattern[];
  voice?: Pattern[];
  onChange: (own: Pattern[] | undefined) => void;
}

/** One pattern list of a language: the voice's own, or one in its place. */
function LanguagePatterns({ label, own, voice, onChange }: LanguagePatternsProps) {
  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between">
        <Label className="text-xs">{label}</Label>
        <label className="flex items-center gap-2 text-xs">
          <Switch
            checked={!!own}
            onCheckedChange={(on: boolean) => onChange(on ? [] : undefined)}
            aria-label={t("Own list for this language: {list}", { list: label })}
          />
          {t("Own list")}
        </label>
      </div>
      {own ? (
        <PatternListEditor
          label={t("In this language")}
          patterns={own}
          onChange={onChange}
          emptyHint={t("No pattern applies in this language.")}
        />
      ) : (
        <p className="text-xs text-muted-foreground">
          {voice?.length
            ? t("The voice's list applies in this language.")
            : t("The voice has no such pattern.")}
        </p>
      )}
    </div>
  );
}

const AS_THE_VOICE = "__voice__";

interface ValueSelectProps {
  label: string;
  value?: string;
  /** Each value with the words shown for it. */
  options: Record<string, string>;
  /** Called without a value where the voice's own applies. */
  onChange: (value: string | undefined) => void;
}

function ValueSelect({ label, value, options, onChange }: ValueSelectProps) {
  return (
    <div className="space-y-1">
      <Label className="text-xs">{label}</Label>
      <Select
        value={value || AS_THE_VOICE}
        onValueChange={(v: string) => onChange(v === AS_THE_VOICE ? undefined : v)}
      >
        <SelectTrigger aria-label={label}>
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value={AS_THE_VOICE}>{t("As in the voice")}</SelectItem>
          {Object.entries(options).map(([of, shown]) => (
            <SelectItem key={of} value={of}>
              {shown}
            </SelectItem>
          ))}
          {value && !(value in options) && <SelectItem value={value}>{value}</SelectItem>}
        </SelectContent>
      </Select>
    </div>
  );
}
