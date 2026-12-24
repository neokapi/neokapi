/**
 * Shared fixtures for voice Storybook stories.
 */

import type {
  VoiceProfile,
  VoiceFinding,
  DimensionScore,
  VoiceComplianceScore,
  VoiceExample,
} from "../../voice/types";

// ---------------------------------------------------------------------------
// Voice Profiles
// ---------------------------------------------------------------------------

export const sampleProfile: VoiceProfile = {
  id: "vp-1",
  name: "Enterprise Documentation",
  description: "Formal, precise tone for API docs and technical guides.",
  tone: {
    personality: ["professional", "precise", "helpful"],
    formality: "formal",
    emotion: "neutral",
    humor: "none",
  },
  style: {
    active_voice: true,
    sentence_length: "medium",
    person_pov: "second",
    contractions: "never",
    prohibited_patterns: [{ regex: "\\bplease\\b", description: "Avoid politeness hedges" }],
    required_patterns: [],
  },
  examples: [
    {
      before: "Simply call the endpoint to get your data.",
      after: "Send a GET request to the /data endpoint to retrieve records.",
      explanation: "Removed subjective 'simply', added specificity.",
    },
    {
      before: "Please click the button to continue.",
      after: "Select Continue to proceed.",
      explanation: "Removed politeness hedge, used precise action verb.",
    },
  ],
  workspace_id: "ws-1",
  version: 3,
  created_at: "2026-01-15T10:00:00Z",
  updated_at: "2026-03-10T14:30:00Z",
  created_by: "user-1",
};

export const casualProfile: VoiceProfile = {
  id: "vp-2",
  name: "Marketing Blog",
  description: "Friendly, conversational tone for blog posts and social media.",
  tone: {
    personality: ["friendly", "enthusiastic", "witty"],
    formality: "casual",
    emotion: "warm",
    humor: "light",
  },
  style: {
    active_voice: true,
    sentence_length: "varied",
    person_pov: "first_plural",
    contractions: "always",
  },
  examples: [
    {
      before: "Utilize our platform to achieve your goals.",
      after: "Use our platform to crush your goals!",
      explanation: "More casual, energetic language.",
    },
  ],
  workspace_id: "ws-1",
  version: 1,
  created_at: "2026-02-20T08:00:00Z",
  updated_at: "2026-03-12T11:00:00Z",
};

export const technicalProfile: VoiceProfile = {
  id: "vp-3",
  name: "SDK Reference",
  description: "Terse, code-oriented style for SDK and library docs.",
  tone: {
    personality: ["concise", "technical", "direct"],
    formality: "technical",
    emotion: "neutral",
    humor: "none",
  },
  style: {
    active_voice: true,
    sentence_length: "short",
    person_pov: "third",
    contractions: "sometimes",
  },
  examples: [],
  workspace_id: "ws-1",
  version: 2,
  created_at: "2026-03-01T10:00:00Z",
  updated_at: "2026-03-15T09:00:00Z",
};

// ---------------------------------------------------------------------------
// Examples
// ---------------------------------------------------------------------------

export const sampleExamples: VoiceExample[] = [
  {
    before: "Simply call the endpoint to get your data.",
    after: "Send a GET request to the /data endpoint to retrieve records.",
    explanation: "Removed subjective 'simply', added specificity.",
  },
  {
    before: "Please click the button to continue.",
    after: "Select Continue to proceed.",
    explanation: "Removed politeness hedge, used precise action verb.",
  },
  {
    before: "It's easy to set up authentication.",
    after: "Authentication setup requires three steps.",
    explanation: "Replaced subjective 'easy' with concrete description.",
    category: "vocabulary",
  },
];

// ---------------------------------------------------------------------------
// Findings
// ---------------------------------------------------------------------------

export const sampleFindings: VoiceFinding[] = [
  {
    category: "vocabulary",
    fails: true,
    message: "Forbidden term 'simple' detected.",
    suggestion: "Replace with 'minimal' or 'straightforward'.",
    position: { kind: "range", start: { run: 0, offset: 12 }, end: { run: 0, offset: 18 } },
    original_text: "simple",
  },
  {
    category: "tone",
    fails: false,
    message: "Sentence uses passive voice.",
    suggestion: "Rewrite in active voice: 'The API returns...'",
    position: { kind: "range", start: { run: 0 }, end: { run: 0, offset: 45 } },
    original_text: "The data is returned by the API.",
  },
  {
    category: "style",
    fails: true,
    message: "Contraction detected in formal profile.",
    suggestion: 'Replace "don\'t" with "do not".',
    position: { kind: "range", start: { run: 0, offset: 22 }, end: { run: 0, offset: 27 } },
    original_text: "don't",
  },
  {
    category: "clarity",
    fails: false,
    message: "Sentence exceeds recommended length (42 words).",
    position: { kind: "range", start: { run: 0 }, end: { run: 0, offset: 280 } },
  },
  {
    category: "compliance",
    fails: true,
    message: "Competitor name mentioned directly.",
    suggestion: "Use a generic reference instead.",
    position: { kind: "range", start: { run: 0, offset: 55 }, end: { run: 0, offset: 63 } },
    original_text: "Acme API",
  },
];

// ---------------------------------------------------------------------------
// Dimension Scores
// ---------------------------------------------------------------------------

export const sampleDimensions: DimensionScore[] = [
  { dimension: "tone", score: 85, penalty: 15, issues: 1 },
  { dimension: "style", score: 62, penalty: 38, issues: 3 },
  { dimension: "vocabulary", score: 45, penalty: 55, issues: 4 },
  { dimension: "clarity", score: 90, penalty: 10, issues: 1 },
  { dimension: "compliance", score: 72, penalty: 28, issues: 2 },
];

export const excellentDimensions: DimensionScore[] = [
  { dimension: "tone", score: 95, penalty: 5, issues: 0 },
  { dimension: "style", score: 92, penalty: 8, issues: 1 },
  { dimension: "vocabulary", score: 88, penalty: 12, issues: 1 },
  { dimension: "clarity", score: 97, penalty: 3, issues: 0 },
  { dimension: "compliance", score: 94, penalty: 6, issues: 0 },
];

export const poorDimensions: DimensionScore[] = [
  { dimension: "tone", score: 30, penalty: 70, issues: 5 },
  { dimension: "style", score: 25, penalty: 75, issues: 8 },
  { dimension: "vocabulary", score: 18, penalty: 82, issues: 12 },
  { dimension: "clarity", score: 40, penalty: 60, issues: 4 },
  { dimension: "compliance", score: 22, penalty: 78, issues: 6 },
];

// ---------------------------------------------------------------------------
// Compliance Scores
// ---------------------------------------------------------------------------

export const sampleScore: VoiceComplianceScore = {
  overall: 71,
  dimensions: sampleDimensions,
  findings: sampleFindings,
  word_count: 1240,
  profile_id: "vp-1",
};

export const excellentScore: VoiceComplianceScore = {
  overall: 93,
  dimensions: excellentDimensions,
  findings: [sampleFindings[1]],
  word_count: 850,
  profile_id: "vp-1",
};

export const poorScore: VoiceComplianceScore = {
  overall: 27,
  dimensions: poorDimensions,
  findings: sampleFindings,
  word_count: 2100,
  profile_id: "vp-1",
};
