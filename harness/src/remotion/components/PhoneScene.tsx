import React from "react";
import { AbsoluteFill, Freeze, staticFile, useCurrentFrame, useVideoConfig } from "remotion";
import { Video } from "@remotion/media";
import type { PhoneClip, ScreencastBeat, ZoomRect } from "../../types.ts";
import { theme } from "./theme.ts";
import { FRAME_H, FRAME_W, PIC_MARGIN_Y } from "./layout.ts";
import type { SceneLayout } from "./layout.ts";
import { BoxMark } from "./Marks.tsx";
import { planPlayback } from "../playback.ts";
import { cardGeometry } from "../../lib/crop.ts";
import { cameraAt, zoomPose } from "../camera.ts";

/**
 * The phone around a clip, as shares of the screen's width: the bezel, the
 * screen's corners, and the camera cut-out, which the simulator leaves out of
 * its recording.
 */
const BEZEL = 0.035;
const CORNER = 0.137;
const ISLAND = { width: 0.313, height: 0.092, top: 0.035 };

/**
 * One beat filmed in the phone app: a phone on the same backdrop as the
 * windows, with the clip on its screen. The camera moves as in DesktopScene,
 * in on an authored region and out again.
 */
export const PhoneScene: React.FC<{
  demoId: string;
  clip: PhoneClip;
  beat: ScreencastBeat;
  sceneDurationFrames: number;
  layout: SceneLayout;
  crop?: ZoomRect;
  zoom?: number;
  highlight?: ZoomRect;
}> = ({ demoId, clip, beat, sceneDurationFrames, layout, crop, zoom, highlight }) => {
  const frame = useCurrentFrame();
  const { fps } = useVideoConfig();
  const geo = cardGeometry(layout, clip.width / clip.height, false);
  const { bw, bh, boxW, boxH } = geo;
  const plan = planPlayback(Math.max(0.1, beat.tEnd - beat.tStart), sceneDurationFrames, fps);
  const cam = cameraAt(frame, sceneDurationFrames, fps, zoomPose(crop ?? beat.zoom, zoom ?? 1, geo), null, null, geo);
  const bezel = BEZEL * bw;
  const mark = highlight ?? beat.highlight ?? null;
  // A phone that folds has its camera in a corner, which its own recording shows.
  const island = clip.width / clip.height < 0.5;
  // Nothing but the backdrop is beside a phone, so it may use the whole frame. Under
  // a chapter line it fades out before it reaches the words.
  const chapter = layout.picTop > PIC_MARGIN_Y;
  const top = chapter ? layout.picTop : 0;
  const fade = chapter ? "linear-gradient(to bottom, transparent, black 32px)" : undefined;

  return (
    <AbsoluteFill style={{ background: theme.bgGrad, fontFamily: theme.fontSans }}>
      <AbsoluteFill style={{ background: "radial-gradient(130% 130% at 50% 40%, rgba(8,11,18,0.16), rgba(4,6,12,0.68))" }} />
      <div style={{ position: "absolute", left: 0, top, width: FRAME_W, height: FRAME_H - top, overflow: "hidden", maskImage: fade }}>
        <div
          style={{
            position: "absolute",
            left: layout.left + (boxW - bw) / 2,
            top: layout.picTop - top + (boxH - bh) / 2,
            width: bw,
            height: bh,
            transformOrigin: "center center",
            transform: `translate(${cam.tx}px, ${cam.ty}px) scale(${cam.s})`,
          }}
        >
          <div
            style={{
              position: "absolute",
              inset: -bezel,
              borderRadius: CORNER * bw + bezel,
              background: "#0b0c10",
              boxShadow: "0 0 0 1.5px rgba(255,255,255,0.16), 0 50px 120px rgba(0,0,0,0.65), 0 8px 28px rgba(0,0,0,0.45)",
            }}
          />
          <div style={{ position: "absolute", inset: 0, borderRadius: CORNER * bw, overflow: "hidden" }}>
            <Freeze frame={plan.playFrames - 1} active={plan.heldFrames > 0 ? (f) => f >= plan.playFrames : false}>
              <Video
                src={staticFile(`${demoId}/${clip.file}`)}
                trimBefore={Math.round(beat.tStart * fps)}
                playbackRate={plan.rate}
                muted
                objectFit="fill"
                name={`beat:${beat.id}`}
                style={{ position: "absolute", inset: 0, width: bw, height: bh }}
              />
            </Freeze>
            {island ? (
              <div
                style={{
                  position: "absolute",
                  left: ((1 - ISLAND.width) / 2) * bw,
                  top: ISLAND.top * bw,
                  width: ISLAND.width * bw,
                  height: ISLAND.height * bw,
                  borderRadius: ISLAND.height * bw,
                  background: "#000",
                }}
              />
            ) : null}
          </div>
          {mark ? <BoxMark left={mark.x * bw} top={mark.y * bh} width={mark.w * bw} height={mark.h * bh} /> : null}
        </div>
      </div>
    </AbsoluteFill>
  );
};
