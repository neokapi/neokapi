/**
 * phone.ts: film a beat in the Bowrain phone app.
 *
 * The app runs on an iOS simulator, as a development build against the same
 * local server as the rest of the take. A Maestro flow makes the gestures and
 * the simulator records its own screen, so a swipe on camera is a real one and
 * its decision is on the server for the next beat.
 *
 * Each beat is a clip of its own. The simulator logs every touch it delivers,
 * and the clip is cut so that the gesture falls on the word that names it.
 */
import { execFile, execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { promisify } from "node:util";
import type { PhoneClip } from "../types.ts";

const run = promisify(execFile);

/** Frames per second of a finished clip, the rate the videos are rendered at. */
const CLIP_FPS = 30;

/** Two touches further apart than this belong to two gestures. */
const GESTURE_GAP_SEC = 0.35;

/** What one phone beat films. */
export interface PhoneShot {
  /** The Maestro flow that makes the gestures, from a screen the beat before left. */
  flow: string;
  /** Its `-e` variables. */
  env?: Record<string, string>;
  /** Which gesture of the flow the narration names, from 0. The last when left out. */
  gesture?: number;
  /** The second of the clip at which that gesture starts. Left out, the clip shows the flow from its start. */
  gestureAt?: number;
  /** How long the clip is. */
  seconds: number;
}

/**
 * The moments, in milliseconds of the clock, at which touches reached the app,
 * from the compact lines of `log stream`.
 */
export function touchTimes(log: string): number[] {
  const out: number[] = [];
  for (const line of log.split("\n")) {
    if (!line.includes("Sending UIEvent")) continue;
    const at = /^(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2}:\d{2}\.\d+)/.exec(line);
    if (at) out.push(new Date(`${at[1]}T${at[2]!.slice(0, 12)}`).getTime());
  }
  return out;
}

/** The start of each gesture, from the touches in order. */
export function gestureStarts(touches: number[]): number[] {
  return touches.filter((t, i) => i === 0 || t - touches[i - 1]! > GESTURE_GAP_SEC * 1000);
}

/** What to keep of a recording, in seconds. */
export interface ClipCut {
  /** Where in the recording the clip starts. */
  from: number;
  /** How long the first frame stands before the recording runs. */
  leadIn: number;
}

/**
 * The cut that puts a gesture at `gestureAt`. A recording that starts too late
 * for that shows its first frame until it catches up.
 */
export function cutAround(gestureInRecording: number, gestureAt: number): ClipCut {
  const from = gestureInRecording - gestureAt;
  return from >= 0 ? { from, leadIn: 0 } : { from: 0, leadIn: -from };
}

/** The ffmpeg filter that makes the clip: a steady rate, held at both ends. */
export function clipFilter(cut: ClipCut, seconds: number): string {
  // The simulator writes a frame only when the screen changes, so the rate is
  // made steady first. Without that a trim lands on the next change.
  return [
    `fps=${CLIP_FPS}`,
    `trim=start=${cut.from.toFixed(3)}`,
    "setpts=PTS-STARTPTS",
    `tpad=start_mode=clone:start_duration=${cut.leadIn.toFixed(3)}:stop_mode=clone:stop_duration=${seconds.toFixed(3)}`,
    `trim=duration=${seconds.toFixed(3)}`,
  ].join(",");
}

/** The simulator the phone beats are filmed on. */
export class Phone {
  constructor(
    private readonly udid: string,
    private readonly outDir: string,
    private readonly theme: "light" | "dark",
    /** The display to record, for a phone that folds and has two (`simctl io enumerate`). */
    private readonly display?: string,
  ) {}

  /** Set the look of the phone and a status bar that says nothing about the day of the take. */
  static async open(udid: string, outDir: string, theme: "light" | "dark", display?: string): Promise<Phone> {
    await run("xcrun", ["simctl", "ui", udid, "appearance", theme]);
    await run("xcrun", [
      "simctl", "status_bar", udid, "override",
      "--time", "9:41", "--dataNetwork", "wifi", "--wifiBars", "3", "--cellularBars", "4",
      "--batteryState", "charged", "--batteryLevel", "100",
    ]);
    return new Phone(udid, outDir, theme, display);
  }

  /** Bring the app to a screen, off camera. */
  async go(flow: string, env: Record<string, string> = {}): Promise<void> {
    await this.maestro(flow, env);
  }

  /** Film one beat. */
  async film(beat: string, shot: PhoneShot): Promise<PhoneClip> {
    const raw = path.join(this.outDir, `_phone-${beat}-${this.theme}.mp4`);
    const touches = this.watchTouches();
    const recording = await this.record(raw);
    try {
      await this.maestro(shot.flow, shot.env ?? {});
      // Keep what follows the gesture: a card that leaves, the next one that comes.
      await new Promise((r) => setTimeout(r, Math.max(1, shot.seconds - (shot.gestureAt ?? 0)) * 1000));
    } finally {
      await recording.stop();
    }
    const starts = gestureStarts(touchTimes(await touches.stop())).filter((t) => t >= recording.startedAt);
    let cut: ClipCut = { from: 0, leadIn: 0 };
    if (shot.gestureAt !== undefined) {
      const at = starts[shot.gesture ?? starts.length - 1];
      if (at === undefined) {
        throw new Error(`phone beat "${beat}": ${shot.flow} made ${starts.length} gestures, and the beat needs number ${(shot.gesture ?? 0) + 1}`);
      }
      cut = cutAround((at - recording.startedAt) / 1000, shot.gestureAt);
    }
    const file = `phone-${beat}-${this.theme}.webm`;
    execFileSync("ffmpeg", [
      "-y", "-i", raw, "-an", "-vf", clipFilter(cut, shot.seconds),
      "-c:v", "libvpx-vp9", "-crf", "18", "-b:v", "0", "-g", "12", "-keyint_min", "12",
      "-deadline", "good", "-cpu-used", "3", "-row-mt", "1", "-pix_fmt", "yuv420p",
      path.join(this.outDir, file),
    ], { stdio: "ignore" });
    fs.rmSync(raw, { force: true });
    const [width, height] = this.size(path.join(this.outDir, file));
    return { file, width, height };
  }

  private size(file: string): [number, number] {
    const out = execFileSync("ffprobe", ["-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0", file], { encoding: "utf8" });
    const [w, h] = out.trim().split(",").map(Number);
    if (!w || !h) throw new Error(`phone clip ${file} has no picture`);
    return [w, h];
  }

  private async maestro(flow: string, env: Record<string, string>): Promise<void> {
    const vars = Object.entries(env).flatMap(([k, v]) => ["-e", `${k}=${v}`]);
    try {
      await run("maestro", ["--device", this.udid, "test", ...vars, flow], { maxBuffer: 16 * 1024 * 1024 });
    } catch (e) {
      const out = (e as { stdout?: string }).stdout ?? "";
      throw new Error(`the phone did not do ${path.basename(flow)}:\n${out.split("\n").slice(-12).join("\n")}`);
    }
  }

  /** Record the simulator's screen until stop(). startedAt is the clock at its first frame. */
  private async record(file: string): Promise<{ startedAt: number; stop: () => Promise<void> }> {
    const display = this.display ? [`--display=${this.display}`] : [];
    const child = spawn("xcrun", ["simctl", "io", this.udid, "recordVideo", "--codec=h264", ...display, "--force", file], { stdio: ["ignore", "ignore", "pipe"] });
    const ended = new Promise<void>((resolve) => child.once("exit", () => resolve()));
    const startedAt = await new Promise<number>((resolve, reject) => {
      let said = "";
      child.stderr.on("data", (d: Buffer) => {
        said += d.toString();
        if (said.includes("Recording started")) resolve(Date.now());
      });
      child.once("exit", (code) => reject(new Error(`the simulator did not record (exit ${code}): ${said.trim()}`)));
    });
    return {
      startedAt,
      stop: async () => {
        // SIGINT ends the file properly; any other signal leaves it unreadable.
        child.kill("SIGINT");
        await ended;
      },
    };
  }

  /** Follow the touches UIKit delivers to the app until stop(), which answers their log. */
  private watchTouches(): { stop: () => Promise<string> } {
    const child = spawn(
      "xcrun",
      ["simctl", "spawn", this.udid, "log", "stream", "--style", "compact", "--level", "debug",
        "--predicate", 'process == "Bowrain" AND category == "EventDispatch"'],
      { stdio: ["ignore", "pipe", "ignore"] },
    );
    let log = "";
    child.stdout.on("data", (d: Buffer) => (log += d.toString()));
    const ended = new Promise<void>((resolve) => child.once("exit", () => resolve()));
    return {
      stop: async () => {
        child.kill("SIGTERM");
        await ended;
        return log;
      },
    };
  }
}
