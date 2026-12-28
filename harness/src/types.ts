/**
 * Shared data contract for the kapi × Claude Code demo harness.
 *
 * Pipeline:  demo.yaml (authored)
 *              → capture (run real `claude` headless)  → capture.json
 *              → artifacts (Playwright screenshots)     → artifacts/*.png
 *              → narrate (TTS)                          → narration.json + audio/*.wav
 *              → render (Remotion)                      → out/<id>.mp4
 *
 * Everything the renderer needs lives under public/<id>/ so Remotion can read it
 * with staticFile().
 */

/** A single demo as authored under demos/<id>/demo.yaml. */
export interface DemoManifest {
  id: string;
  title: string;
  subtitle: string;
  /** Which kapi/skill aspects this demo exercises (listed in the docs). */
  aspects: string[];
  /**
   * The closing card: one instruction and one pointer. The line defaults to
   * the demo title; the pointer defaults to the brand's site. A pointer is a
   * docs slug or a command, set in the mono face.
   */
  outro?: OutroSpec;
  /** Difficulty / audience tag, e.g. "zero-to-hero", "use-case", "framework". */
  kind: string;
  /**
   * When set, this demo is published into the docs site as theme-matched videos:
   * `<publishAs>-light.webm` / `<publishAs>-dark.webm` under web/static/video/kapi/.
   * Demos without it are previews only (not shipped on the website).
   */
  publishAs?: string;
  /**
   * Terminal style:
   *   "claude" (default) — a live Claude Code session (`prompt` required, capture runs claude).
   *   "shell"            — a scripted plain shell session (`script` required, no Claude). The
   *                        commands run for real and their output is recorded deterministically;
   *                        the renderer frames them as a normal terminal (no Claude chrome).
   *   "desktop"          — a Kapi Desktop UI walkthrough. Capture runs the Playwright recorder
   *                        (src/driver/record-desktop.ts) against the real desktop frontend and
   *                        writes screencast.json + light/dark webms; the renderer replays the
   *                        screencast inside the macOS window frame with per-beat zoom.
   */
  terminal?: "claude" | "shell" | "desktop";
  /** Card branding: "claude" (default) → kapi × Claude Code lockup; "kapi" → toolbox lockup; "desktop" → kapi · Desktop; "bowrain" → Bowrain logo + wordmark. */
  brand?: "claude" | "kapi" | "desktop" | "bowrain";
  /**
   * Recording target for `terminal: "desktop"` demos:
   *   "desktop" (default) — the kapi-desktop frontend via the wbridge.
   *   "web"               — the real bowrain web app (external running stack),
   *                         authed via the bowrain_session cookie (record-desktop.ts).
   *   "bowrain-desktop"   — the real Bowrain Desktop app via its own wbridge,
   *                         auto-connected to a running bowrain-server.
   */
  target?: "desktop" | "web" | "bowrain-desktop";
  /**
   * For a Kapi Desktop demo: the width of the app's window in its own pixels
   * (default 1920). The window keeps the frame's 16:9 shape and fills it, so a
   * narrower window shows less of the app and larger text.
   */
  windowWidth?: number;
  /** Displayed working-directory label in the terminal title bar (cosmetic; default ~/project). */
  cwd?: string;
  /** Ordered commands for a `terminal: "shell"` demo (run via `sh -c`, so globs expand). */
  script?: ScriptStep[];
  /**
   * For a scripted shell demo: the width of the terminal, in characters. Each
   * command then runs in a pseudo-terminal of that width, so kapi fits its
   * tables to the window of the film. The window has room for 87.
   */
  columns?: number;
  /**
   * Repo-relative directory to seed the sandbox from, instead of the demo's own
   * `fixtures/`. A demo that drives a committed sample project points here
   * (`samples/northsea`), so the tree in the recording is the tree a reader
   * clones and the two cannot drift apart. A path that does not exist is a hard
   * capture error rather than an empty sandbox.
   */
  fixturesFrom?: string;
  /**
   * Opt a demo back into kapi project discovery, for a demo whose sandbox IS a
   * kapi project (a recipe at its root). Applies to both scripted-shell and
   * Claude-driven captures. The sandbox lives in os.tmpdir(), outside the repo,
   * so the dogfood project is unreachable from it; the rest of the isolation
   * contract (config dir, XDG roots, plugins-dir-only) still applies. Without
   * this every command would have to carry `-p`, which is chrome the viewer has
   * to learn to ignore.
   */
  project?: boolean;
  /** The task prompt handed to Claude Code (required unless `terminal: "shell"`). */
  prompt?: string;
  /** Whether the demo needs the Gemini AI path (translate / AI brand). */
  needsAi: boolean;
  /**
   * When true, narrate the whole video as ONE continuous Gemini read (one audio
   * track, word-proportional scene timing) instead of one clip per scene. A
   * single take keeps the voice's speed and tone perfectly uniform — no
   * per-scene time-stretching, which can leave audible drift. Best for short
   * demos where exact per-scene sync matters less than a seamless voice.
   * (Also forced globally by NARRATION_ONESHOT=1.)
   */
  oneshot?: boolean;
  /**
   * When true, run kapi as an MCP server (`kapi mcp`) instead of loading the skill
   * plugin, and forbid the Bash tool so Claude must drive kapi through MCP tool calls.
   * Demonstrates the MCP integration path.
   */
  mcp?: boolean;
  /** Optional model override for the capture (default: sonnet). */
  model?: string;
  /** Seconds before the headless claude run is killed. */
  captureTimeoutSec?: number;
  /** Extra setup commands run inside the sandbox before claude starts (e.g. seed a terms store). */
  setup?: string[];
  /** Optional extra context appended to the sandbox CLAUDE.md (per-demo environment notes). */
  claudeNote?: string;
  /** Visual artifacts to capture from the sandbox after the run. */
  artifacts: ArtifactSpec[];
  /** Ordered narration scenes that drive the video timeline. */
  narration: NarrationSpec[];
  /**
   * Per-locale narration overlays, keyed by BCP-47 locale (e.g. "nb").
   *
   * NOT authored in demo.yaml (an inline `locales:` block is rejected at
   * load time). Overlays are populated by loadManifest from GENERATED
   * sidecar files — `demo.<locale>.yaml` next to demo.yaml, produced by the
   * dogfood l10n pipeline (`make l10n`, content memory-driven; see the
   * kapi-demos entry in the root kapi.yaml). Never hand-edit a
   * sidecar: fix the content memory seed
   * (.kapi/memory/demo-narration-<lang>.memory.json) and regenerate.
   *
   * The `narration` array in demo.yaml is the English (en) master and stays
   * the single source of scene structure: ids, kinds, beats, artifacts,
   * holds and timing all come from it. A locale overlay only re-voices
   * scenes — each entry references a scene `id` and supplies the locale's
   * spoken `text` (and optionally a `caption`); everything else is
   * inherited from the master scene. Sidecar entries whose text is still
   * English (a content memory miss — pending translation work) or whose scene id no
   * longer exists (source drift) are dropped at load time, so a stale
   * sidecar degrades gracefully to English.
   *
   * Scenes without an override fall back to the English text, EXCEPT for
   * published demos (`publishAs` set): there the narrate stage requires full
   * coverage of every spoken scene, so a published video is never shipped
   * with mixed-language narration.
   *
   * Outputs are suffixed per locale (the default locale "en" keeps today's
   * unsuffixed names): narration-<locale>.json + audio-<locale>/, then
   * out/<id>-<locale>[-light].mp4 and <publishAs>-<locale>-{light,dark}.webm.
   * Select a locale with `--locale=<bcp47>` (or HARNESS_LOCALE) on the
   * narrate/render/publish stages.
   */
  locales?: Record<string, DemoLocaleOverlay>;
}

/** One locale's overlay over the authored demo (see DemoManifest.locales).
 *  Built by loadManifest from a generated demo.<locale>.yaml sidecar. */
export interface DemoLocaleOverlay {
  /** Localized demo title, when the sidecar carries a translation. */
  title?: string;
  /** Localized demo subtitle, when the sidecar carries a translation. */
  subtitle?: string;
  /** Scene-by-scene narration overrides, matched to NarrationSpec by `id`. */
  narration: NarrationOverrideSpec[];
}

/** A localized narration scene: the locale's text for an existing scene id. */
export interface NarrationOverrideSpec {
  /** The id of the master narration scene this overrides. */
  id: string;
  /** The spoken narration in this locale. */
  text: string;
  /** Optional localized on-screen caption (defaults to a trim of `text`). */
  caption?: string;
}

/** One step of a scripted shell demo: either a visible "# comment" beat or a command. */
export interface ScriptStep {
  /** A shell command to run + record (run via `sh -c`, so wildcards expand). */
  command?: string;
  /** A "# ..." annotation line shown in the terminal (no command run). */
  comment?: string;
  /**
   * The exit code — or codes — this step is expected to produce. Defaults to 0,
   * so any command that fails without saying it would fails the capture.
   *
   * A step whose non-zero result is the substance of the beat declares it here:
   * `expectExit: 3` for a gate that must fail on camera, `expectExit: [0, 1]`
   * for a search whose "found nothing" is a legitimate answer. The declaration
   * binds in both directions — a step that declares 3 and exits 0 is as broken a
   * take as one that exits 1 without declaring anything, because in both cases
   * the recording no longer shows what the demo says it shows.
   */
  expectExit?: number | number[];
  /**
   * Lines a person types into the command, one per question. A step with keys
   * runs in a pseudo-terminal (scripts/pty-run.py), so a command that asks only
   * at a terminal asks, and each line is typed once the question is on screen.
   * The terminal echoes it, so the recording shows the answer beside its prompt.
   */
  keys?: string[];
  /** Clear the window before this command, so it and its output are alone on the screen. */
  clear?: boolean;
  /**
   * A command run just before this one and left out of the recording, for what
   * happens elsewhere meanwhile: the translator who fills in a file, the
   * colleague who corrects one. It must exit with 0.
   */
  before?: string;
}

/** How to capture one visual artifact after the Claude run finishes. */
export interface ArtifactSpec {
  id: string;
  caption: string;
  /**
   * - "url": screenshot a running URL (a dev server started via `serve`).
   * - "html": screenshot a static HTML file (relative to sandbox).
   * - "report": render a kapi JSON/CSV/.properties output file into an HTML report card.
   * - "command": run a shell/kapi command in the sandbox snapshot and render its stdout
   *   as a report — REAL, deterministic kapi output, not a file Claude happened to save.
   * - "image": an image already present in the sandbox (copied as-is).
   * - "codediff": render `path` from the pristine fixture (before) and the post-run
   *   snapshot (after) side by side, for a before/after source comparison.
   */
  source: "url" | "html" | "report" | "command" | "image" | "docx" | "codediff";
  /** For url: the path to open; for html/report/image: a sandbox-relative file path. */
  path?: string;
  /** For "command": the command to run (kapi on PATH, isolated env). */
  command?: string;
  /**
   * For "command"/"html"/"report": which copy of the project to read.
   * - "snapshot" (default): the final sandbox state after the run (in-place edits applied).
   * - "fixture": the pristine starting files — use for a "before" card when the run edits
   *   the file in place (git-style), so before/after aren't the same post-run file.
   */
  from?: "snapshot" | "fixture";
  /** For "url": a shell command to start a server in the sandbox (background). */
  serve?: string;
  /** For "url": port to wait for. */
  port?: number;
  /** For "url": how long to wait for the server to respond (default 180s — covers a Next build+start). */
  serveTimeoutMs?: number;
  /** For "url": extra ms to wait after load before the screenshot (e.g. for a client locale swap). */
  settleMs?: number;
  /** For "report": the kind of kapi report to render. */
  report?: "brand" | "term-check" | "stats" | "glossary" | "catalog" | "markdown" | "json" | "code";
  /**
   * For "docx": show the first page as a word processor draws it, cut to this
   * region of the page. LibreOffice (`soffice`) draws it. Without it, the
   * document's text is shown on a card.
   */
  page?: ZoomRect;
  /** For "report" catalog/json: optional title + subtitle on the rendered card. */
  reportTitle?: string;
  reportSub?: string;
  /** Viewport. */
  width?: number;
  height?: number;
}

/** The closing card's two lines (see DemoManifest.outro). */
export interface OutroSpec {
  /** One instruction: what the viewer can do today. */
  line?: string;
  /** One pointer: a docs slug or a command, drawn in the mono face. */
  pointer?: string;
}

/**
 * Where a desktop beat's camera crops to. Either a selector the recorder
 * resolves against the live page when the beat's actions have settled (the
 * union of every listed selector's box), or a box in normalized [0,1] window
 * coordinates the renderer uses as it is.
 */
export interface BeatCrop {
  selector?: string | string[];
  x?: number;
  y?: number;
  w?: number;
  h?: number;
}

/**
 * What the scene draws attention to, hand-drawn by frame (rough-notation).
 *   text     terminal scenes: every output line containing one of the strings
 *            is highlighted as it appears
 *   selector desktop scenes: an element the recorder resolves at record time
 *            into a box the renderer draws around. Artifact scenes of source
 *            html or url: an element of the page, or a list of them, each
 *            with a box of its own
 *   box      desktop and artifact scenes: a normalized box over the window or
 *            the image
 * A bare string in demo.yaml is shorthand for `text`.
 */
export interface BeatHighlight {
  text?: string | string[];
  selector?: string | string[];
  box?: ZoomRect;
}

/**
 * One narration scene. Its audio duration drives how long the scene is on
 * screen; the beat fields below shape the picture under it. Every field is
 * optional and a demo that sets none behaves as it did before the fields
 * existed.
 */
export interface NarrationSpec {
  id: string;
  /**
   * - "title": opening title card.
   * - "prompt": full-screen the user's actual request (what they typed).
   * - "terminal": shows the Claude Code session replay (the real transcript).
   * - "artifact": full-screen a captured artifact.
   * - "desktop": replays a Kapi Desktop screencast beat inside the macOS window (with zoom).
   * - "outro": closing card.
   */
  kind: "title" | "prompt" | "terminal" | "artifact" | "desktop" | "outro";
  /** The spoken narration for this scene. */
  text: string;
  /**
   * One line, the consequence of the beat, drawn as the chapter line above the
   * window for the whole scene. The spoken words themselves are captioned
   * from the audio (captions.json), so leave this out unless the line adds
   * something the transcript does not.
   */
  caption?: string;
  /** For kind="artifact": which ArtifactSpec.id to show. */
  artifact?: string;
  /** For kind="desktop": which screencast beat id to play (see screencast.json). */
  beat?: string;
  /**
   * Seconds the scene stays on screen at least. The desktop recorder keeps the
   * beat on camera this long, so the recorded beat is about as long as the
   * narration over it; the renderer holds the last frame when the picture is
   * still shorter. Default: the narration's measured length when the recorder
   * finds a narration.json, else none.
   */
  hold?: number;
  /** For kind="desktop": the region the camera crops to (see BeatCrop). Default: the walk's own. */
  crop?: BeatCrop;
  /**
   * For kind="desktop": a multiplier on the crop's fitted scale, 1 to 3. The
   * fitted scale fills the frame with the crop region (clamped to 1 to 2.5);
   * `zoom: 1` on a crop shows the whole window.
   */
  zoom?: number;
  /** What to draw attention to (see BeatHighlight). */
  highlight?: BeatHighlight | string;
  /**
   * For kind="terminal" in a scripted shell demo: the 1-based index of the
   * last `script` step (command or comment) revealed by the end of this scene.
   * Scenes that leave it unset reveal an even share between the anchors
   * around them, which for a demo with no anchors is the uniform reveal.
   */
  through?: number;
  /**
   * For kind="terminal" in a scripted shell demo: the spoken word at the end of
   * which the scene's command is entered. The command is typed just before it,
   * and its output appears just after. A scene with several commands takes a
   * list, one word for each in order; a word more for each of a command's
   * `keys` types the answers on their words too. Without it, the scene reveals
   * its commands and output evenly over its length.
   */
  enter?: string | string[];
}

// ──────────────────────────────────────────────────────────────────────────
// Capture output (written to public/<id>/capture.json)
// ──────────────────────────────────────────────────────────────────────────

export type TimelineEvent =
  | { i: number; kind: "prompt"; text: string }
  | { i: number; kind: "thinking"; text: string }
  | { i: number; kind: "text"; text: string }
  | { i: number; kind: "tool_use"; id: string; tool: string; title: string; command?: string; detail?: string }
  | { i: number; kind: "tool_result"; forId: string; output: string; isError: boolean }
  | { i: number; kind: "skill"; name: string }
  // Scripted-shell demo events (terminal: "shell") — a plain `$ command` + its real output.
  // `clear`: the window is cleared before the command.
  | { i: number; kind: "command"; text: string; clear?: boolean }
  // `questions`: the lengths of the text at which the command waited for an answer.
  | { i: number; kind: "output"; text: string; isError: boolean; questions?: number[] }
  | { i: number; kind: "comment"; text: string }
  // The kapi check Stop hook fired and blocked Claude from finishing, with the
  // gate findings to fix. `findings` are the parsed "ERROR/WARNING [gate] …" lines.
  | { i: number; kind: "hook_block"; reason: string; findings: string[] }
  // A later Stop fired and the gates passed — Claude is allowed to finish.
  | { i: number; kind: "hook_pass" }
  // A Stop fired and the gates did not run, so the hook let Claude finish with a
  // notice and no verdict. `cause` is the did-not-run cause the notice names
  // (checker_invalid, nothing_to_check, content_not_checked), absent when it
  // names none; `message` is the notice as the hook wrote it.
  | { i: number; kind: "hook_did_not_run"; cause?: string; message: string }
  | { i: number; kind: "result"; text: string };

export interface DemoCapture {
  id: string;
  title: string;
  subtitle: string;
  aspects: string[];
  prompt: string;
  /** "claude" (default), "shell" or "desktop": selects the scene renderer + card branding. */
  terminal?: "claude" | "shell" | "desktop";
  brand?: "claude" | "kapi" | "desktop" | "bowrain";
  /** Working-directory label shown in the terminal title bar (shell demos). */
  cwd?: string;
  events: TimelineEvent[];
  meta: {
    model: string;
    durationMs: number;
    numTurns: number;
    costUsd?: number;
    capturedAt: string;
    /** kapi/tool failures detected in this capture (record-time audit). Empty = clean. */
    errors: CaptureError[];
  };
}

/** A failed tool result surfaced to Claude during the session (e.g. a kapi command that errored). */
export interface CaptureError {
  /** The tool that produced it (Bash, mcp__kapi__pseudo_translate, …). */
  tool: string;
  /** The command or tool title that failed. */
  command: string;
  /** First meaningful line(s) of the error. */
  snippet: string;
  /** True if the tool_result was flagged is_error; false if matched by pattern only. */
  hardError: boolean;
}

// ──────────────────────────────────────────────────────────────────────────
// Narration output (written to public/<id>/narration.json)
// ──────────────────────────────────────────────────────────────────────────

export interface NarrationScene {
  id: string;
  kind: NarrationSpec["kind"];
  text: string;
  caption: string;
  artifact?: string;
  /** For kind="desktop": which screencast beat id to play. */
  beat?: string;
  /** staticFile-relative path to the audio, e.g. "audio/intro.wav". */
  audio?: string;
  /**
   * With a one-shot track (NarrationManifest.fullAudio): this scene's span in
   * that track, seconds. The renderer plays exactly this segment under the
   * scene, so a scene held longer than its words gets silence rather than the
   * next scene's words.
   */
  audioFrom?: number;
  audioTo?: number;
  /** Audio duration in seconds (0 for silent scenes). */
  durationSec: number;
  /** Extra hold after audio. */
  holdSec: number;
  /** The authored floor on the scene's length, seconds (NarrationSpec.hold). */
  hold?: number;
}

export interface NarrationManifest {
  id: string;
  backend: string;
  voice: string;
  /** BCP-47 locale of this narration (absent = "en", the default). */
  locale?: string;
  scenes: NarrationScene[];
  /**
   * One-shot narration: a single continuous track for the whole video (staticFile
   * path, e.g. "audio/_narration.wav"). When set, the renderer plays this one
   * track instead of per-scene clips, so the voice's tempo and tone stay uniform
   * end to end. Each scene names its span in it (audioFrom/audioTo).
   */
  fullAudio?: string;
  /**
   * How scene lengths were derived: "measured" from per-scene clips or from a
   * one-shot track split on the transcript, "word-share" when the one-shot
   * track could not be aligned and each scene took its share of words.
   */
  sceneTiming?: "measured" | "word-share";
  /** staticFile-relative path to the captions file, e.g. "captions.json". */
  captions?: string;
}

/**
 * Timed captions for one video (public/<id>/captions[-<locale>].json),
 * transcribed from the narration audio with token timestamps. Each scene
 * carries its own list, in milliseconds from the start of that scene's audio,
 * so a page never straddles a cut and the renderer lays it out from the
 * scene's start frame.
 */
export interface CaptionsFile {
  id: string;
  locale?: string;
  /** What produced the timings, e.g. "whisper.cpp 1.7.6 small.en". */
  engine: string;
  scenes: Array<{ id: string; captions: TimedCaption[] }>;
}

/** One caption token, the shape @remotion/captions consumes. */
export interface TimedCaption {
  text: string;
  startMs: number;
  endMs: number;
  timestampMs: number | null;
  confidence: number | null;
}

/**
 * The presentation half of a demo (public/<id>/beats[-<locale>].json), written
 * from demo.yaml by every harness run before it renders, so a change to a
 * beat's caption, crop or highlight reaches the composition without a new
 * narration. narration.json keeps what only the audio knows.
 */
export interface BeatsFile {
  id: string;
  locale?: string;
  cards: CardsSpec;
  scenes: ScenePresentation[];
}

/** The two cards' text: title and outro. */
export interface CardsSpec {
  title: string;
  subtitle: string;
  outroLine: string;
  outroPointer: string;
}

/** A narration scene's authored picture fields, by scene id. */
export interface ScenePresentation {
  id: string;
  kind: NarrationSpec["kind"];
  caption?: string;
  artifact?: string;
  beat?: string;
  hold?: number;
  /** A crop box; a selector crop is resolved by the recorder into screencast.json. */
  crop?: ZoomRect;
  zoom?: number;
  /** Normalized; a selector highlight is resolved by the recorder into screencast.json. */
  highlight?: BeatHighlight;
  through?: number;
  enter?: string | string[];
}

/** Per-artifact metadata written to public/<id>/artifacts.json. */
export interface CapturedArtifact {
  id: string;
  caption: string;
  /** staticFile-relative path, e.g. "artifacts/app-fr.png". */
  image: string;
  width: number;
  height: number;
  /** Where the elements that scenes mark by selector are in the picture. */
  boxes?: Record<string, ZoomRect>;
}

/** Top-level registry written to public/registry.json for the Remotion Root. */
export interface DemoRegistryEntry {
  id: string;
  title: string;
  hasCapture: boolean;
  hasNarration: boolean;
}

// ──────────────────────────────────────────────────────────────────────────
// Desktop screencast (written to public/<id>/screencast.json by record-desktop)
// ──────────────────────────────────────────────────────────────────────────

/** A normalized [0,1] zoom rect over the screencast frame, or null = full frame. */
export interface ZoomRect {
  x: number;
  y: number;
  w: number;
  h: number;
}

/** One recorded walkthrough beat: a time span in the screencast + its zoom region. */
export interface ScreencastBeat {
  id: string;
  /** Seconds from the start of the recording. */
  tStart: number;
  tEnd: number;
  zoom: ZoomRect | null;
  /**
   * Seconds from the start of the recording at which the region's elements
   * first showed, when that was after the beat began. A dialog the beat opens
   * is one: the camera waits for it rather than zooming onto the empty space
   * it will fill.
   */
  zoomAt?: number;
  /**
   * How the beat opens, whatever the distance from the shot before it: "wide"
   * on the whole window, "close" on that shot, from which the camera goes
   * straight to the beat's own.
   */
  opens?: "wide" | "close";
  /** The element the beat's highlight selector resolved to, when it declared one. */
  highlight?: ZoomRect | null;
  /** For a beat filmed in the phone app: its own recording, which tStart and tEnd then count in. */
  clip?: PhoneClip;
}

/** One beat filmed on the iOS simulator, a video of the phone's screen (see driver/phone.ts). */
export interface PhoneClip {
  /** The file under public/<id>/. */
  file: string;
  width: number;
  height: number;
}

/** The recorded Kapi Desktop walkthrough — light + dark webms and per-theme beats. */
export interface Screencast {
  width: number;
  height: number;
  video: { light: string; dark: string };
  beats: { light: ScreencastBeat[]; dark: ScreencastBeat[] };
  /** Seconds from the start of each recording at which the cursor clicked. */
  clicks?: { light: number[]; dark: number[] };
}
