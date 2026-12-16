package profile

// VoiceKey is the voice profile as a stored translation's keys read it: the
// context fingerprint the staleness gate recomputes (GovernanceContext) and
// the AI translate tool's reuse key. Two profiles with the same key govern a
// translation the same way.
//
// It renders the fields that reach the translate prompt, in a frozen form. The
// prompt's own wording (RenderVoiceGuideCompact) may change without moving the
// key, so a rewording of the voice section serves every stored translation
// again and makes none of them stale. A change to what the profile says (a
// tone, a pattern, an example, a carried term) moves the key, and the
// translations it governs are drafted again.
//
// The rendering is pinned by testdata/voice_key.golden. A new profile field
// that reaches the prompt must reach the key as well
// (TestVoiceKeyCoversWhatThePromptReads), and adding it moves the key only for
// profiles that set it.
func VoiceKey(p *VoiceProfile) string { return voiceGuideCompactV1(p) }
