import { Button, ChangeButton, Card, Input, Label, Switch } from "@neokapi/ui-primitives";
import { useState, useCallback } from "react";
import type {
  CreateVoiceProfileRequest,
  VoiceProfile,
  ToneProfile,
  StyleRules,
  VoiceExample,
  LocaleOverride,
  PersonaOverride,
} from "./types";
import { ArrowLeft, Check } from "../components/icons";
import { defaultTone, defaultStyle } from "./defaults";
import { DEFAULT_MIN_SCORE } from "./complianceBar";
import { MIN_SCORE_HELP, minScoreFieldValue, parseMinScore } from "./minScore";
import { ToneSpectrumSelector } from "./ToneSpectrumSelector";
import { PersonalityTagPicker } from "./PersonalityTagPicker";
import { VoicePreview } from "./VoicePreview";
import { PatternListEditor } from "./PatternListEditor";
import { ExamplesEditor } from "./ExamplesEditor";
import { LanguagesEditor } from "./LanguagesEditor";
import { PersonasEditor } from "./PersonasEditor";
import {
  formalitySpectrum,
  emotionSpectrum,
  humorSpectrum,
  sentenceLengthSpectrum,
  povSpectrum,
  contractionsSpectrum,
} from "./data/tone-spectrums";

interface VoiceProfileWizardProps {
  profile?: VoiceProfile;
  /**
   * `opened` is the profile the person started from. The page can hold a later
   * one by now, which the person has not seen.
   */
  onSave: (data: CreateVoiceProfileRequest, opened?: VoiceProfile) => void;
  onCancel: () => void;
}

const steps = [
  { key: "identity", label: "Identity" },
  { key: "tone", label: "Tone" },
  { key: "style", label: "Style" },
  { key: "content", label: "Examples" },
  { key: "languages", label: "Languages" },
  { key: "personas", label: "Personas" },
] as const;

type StepKey = (typeof steps)[number]["key"];

export function VoiceProfileWizard({ profile, onSave, onCancel }: VoiceProfileWizardProps) {
  const [opened] = useState(profile);
  const [currentStep, setCurrentStep] = useState<StepKey>("identity");
  const [name, setName] = useState(profile?.name ?? "");
  const [description, setDescription] = useState(profile?.description ?? "");
  const [tone, setTone] = useState<ToneProfile>(profile?.tone ?? defaultTone());
  const [style, setStyle] = useState<StyleRules>(profile?.style ?? defaultStyle());
  const [examples, setExamples] = useState<VoiceExample[]>(profile?.examples ?? []);
  const [locales, setLocales] = useState<Record<string, LocaleOverride>>(profile?.locales ?? {});
  const [personas, setPersonas] = useState<Record<string, PersonaOverride>>(
    profile?.personas ?? {},
  );
  const [minScoreText, setMinScoreText] = useState(minScoreFieldValue(profile?.min_score));

  const minScore = parseMinScore(minScoreText);
  const currentIndex = steps.findIndex((s) => s.key === currentStep);

  const handleNext = useCallback(() => {
    if (currentIndex < steps.length - 1) {
      setCurrentStep(steps[currentIndex + 1].key);
    }
  }, [currentIndex]);

  const handleBack = useCallback(() => {
    if (currentIndex > 0) {
      setCurrentStep(steps[currentIndex - 1].key);
    }
  }, [currentIndex]);

  const handleSubmit = useCallback(() => {
    const bar = parseMinScore(minScoreText);
    if (!bar.valid) return;
    onSave(
      {
        name,
        description,
        tone,
        style,
        examples,
        locales,
        personas,
        min_score: bar.value,
      },
      opened,
    );
  }, [name, description, tone, style, examples, locales, personas, minScoreText, onSave, opened]);

  const isLastStep = currentIndex === steps.length - 1;
  const canProceed = currentStep === "identity" ? name.trim().length > 0 && minScore.valid : true;

  return (
    <div className="space-y-6">
      {/* Header */}
      <div className="flex items-center gap-3">
        <Button variant="ghost" size="icon" onClick={onCancel}>
          <ArrowLeft className="w-4 h-4" />
        </Button>
        <h1 className="text-lg font-semibold">{profile ? "Edit Profile" : "New Voice Profile"}</h1>
      </div>

      <div className="flex gap-6">
        {/* Left: Stepper + Content */}
        <div className="flex-1 min-w-0 space-y-6">
          {/* Step indicator */}
          <nav className="flex gap-1">
            {steps.map((step, i) => {
              const isActive = step.key === currentStep;
              const isComplete = i < currentIndex;
              return (
                <button
                  key={step.key}
                  type="button"
                  onClick={() => setCurrentStep(step.key)}
                  className={`flex items-center gap-2 rounded-full px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer border-none ${
                    isActive
                      ? "bg-primary text-primary-foreground"
                      : isComplete
                        ? "bg-primary/10 text-primary"
                        : "bg-muted text-muted-foreground"
                  }`}
                >
                  <span
                    className={`flex h-5 w-5 items-center justify-center rounded-full text-[10px] font-bold ${
                      isActive
                        ? "bg-primary-foreground/20"
                        : isComplete
                          ? "bg-primary/20"
                          : "bg-muted-foreground/20"
                    }`}
                  >
                    {isComplete ? <Check className="w-3 h-3" /> : i + 1}
                  </span>
                  {step.label}
                </button>
              );
            })}
          </nav>

          {/* Step content */}
          {currentStep === "identity" && (
            <Card className="p-5 space-y-4">
              <div>
                <h2 className="text-sm font-semibold">Profile Identity</h2>
                <p className="text-xs text-muted-foreground mt-1">
                  Give your voice a name and brief description.
                </p>
              </div>
              <div className="space-y-2">
                <Label htmlFor="profile-name">Name</Label>
                <Input
                  id="profile-name"
                  value={name}
                  onChange={(e: React.ChangeEvent<HTMLInputElement>) => setName(e.target.value)}
                  placeholder="e.g. Enterprise Documentation"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="profile-desc">Description</Label>
                <Input
                  id="profile-desc"
                  value={description}
                  onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                    setDescription(e.target.value)
                  }
                  placeholder="Brief description of this voice profile"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="profile-min-score">On-brand bar</Label>
                <Input
                  id="profile-min-score"
                  type="number"
                  min={0}
                  max={100}
                  value={minScoreText}
                  onChange={(e: React.ChangeEvent<HTMLInputElement>) =>
                    setMinScoreText(e.target.value)
                  }
                  placeholder={String(DEFAULT_MIN_SCORE)}
                  aria-invalid={!minScore.valid}
                  data-testid="profile-min-score"
                />
                <p
                  className={`text-xs ${minScore.valid ? "text-muted-foreground" : "text-destructive"}`}
                >
                  {minScore.valid
                    ? MIN_SCORE_HELP
                    : "The bar must be a whole number between 0 and 100."}
                </p>
              </div>
            </Card>
          )}

          {currentStep === "tone" && (
            <Card className="p-5 space-y-6">
              <div>
                <h2 className="text-sm font-semibold">Tone & Personality</h2>
                <p className="text-xs text-muted-foreground mt-1">
                  Define how your brand sounds. Pick personality traits and adjust the dials.
                </p>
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
                  setTone((prev) => ({
                    ...prev,
                    formality: formality as ToneProfile["formality"],
                  }))
                }
              />
              <ToneSpectrumSelector
                label="Emotion"
                options={emotionSpectrum}
                value={tone.emotion}
                onChange={(emotion) =>
                  setTone((prev) => ({
                    ...prev,
                    emotion: emotion as ToneProfile["emotion"],
                  }))
                }
              />
              <ToneSpectrumSelector
                label="Humor"
                options={humorSpectrum}
                value={tone.humor}
                onChange={(humor) =>
                  setTone((prev) => ({
                    ...prev,
                    humor: humor as ToneProfile["humor"],
                  }))
                }
              />
            </Card>
          )}

          {currentStep === "style" && (
            <Card className="p-5 space-y-6">
              <div>
                <h2 className="text-sm font-semibold">Writing Style</h2>
                <p className="text-xs text-muted-foreground mt-1">
                  Control the structural aspects of your writing.
                </p>
              </div>

              <div className="flex items-center justify-between rounded-md border border-border/50 bg-muted/30 px-3 py-2.5">
                <div>
                  <div className="text-sm font-medium">Active Voice</div>
                  <div className="text-xs text-muted-foreground">
                    Prefer active voice over passive constructions
                  </div>
                </div>
                <Switch
                  checked={style.active_voice}
                  onCheckedChange={(v: boolean) =>
                    setStyle((prev) => ({ ...prev, active_voice: v }))
                  }
                />
              </div>

              <ToneSpectrumSelector
                label="Sentence Length"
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
                label="Point of View"
                options={povSpectrum}
                value={style.person_pov}
                onChange={(v) =>
                  setStyle((prev) => ({
                    ...prev,
                    person_pov: v as StyleRules["person_pov"],
                  }))
                }
              />
              <ToneSpectrumSelector
                label="Contractions"
                options={contractionsSpectrum}
                value={style.contractions}
                onChange={(v) =>
                  setStyle((prev) => ({
                    ...prev,
                    contractions: v as StyleRules["contractions"],
                  }))
                }
              />

              <PatternListEditor
                label="Prohibited Patterns"
                patterns={style.prohibited_patterns ?? []}
                onChange={(prohibited_patterns) =>
                  setStyle((prev) => ({ ...prev, prohibited_patterns }))
                }
              />
              <PatternListEditor
                label="Required Patterns"
                patterns={style.required_patterns ?? []}
                onChange={(required_patterns) =>
                  setStyle((prev) => ({ ...prev, required_patterns }))
                }
              />
            </Card>
          )}

          {currentStep === "content" && (
            <Card className="p-5">
              <ExamplesEditor examples={examples} onChange={setExamples} />
            </Card>
          )}

          {currentStep === "languages" && (
            <Card className="p-5">
              <LanguagesEditor locales={locales} onChange={setLocales} style={style} />
            </Card>
          )}

          {currentStep === "personas" && (
            <Card className="p-5">
              <PersonasEditor
                personas={personas}
                onChange={setPersonas}
                seedTone={tone}
                seedStyle={style}
              />
            </Card>
          )}

          {/* Navigation */}
          <div className="flex items-center gap-3 justify-between">
            <div>
              {currentIndex > 0 && (
                <Button variant="outline" onClick={handleBack}>
                  Back
                </Button>
              )}
            </div>
            <div className="flex items-center gap-3">
              <Button variant="outline" onClick={onCancel}>
                Cancel
              </Button>
              {isLastStep ? (
                <ChangeButton onClick={handleSubmit} disabled={!name.trim() || !minScore.valid}>
                  {profile ? "Save Changes" : "Create Profile"}
                </ChangeButton>
              ) : (
                <Button onClick={handleNext} disabled={!canProceed}>
                  Next
                </Button>
              )}
            </div>
          </div>
        </div>

        {/* Right: Live preview (hidden on small screens) */}
        <div className="hidden lg:block w-72 shrink-0">
          <div className="sticky top-6">
            <VoicePreview tone={tone} style={style} />
          </div>
        </div>
      </div>
    </div>
  );
}
