// The lines that show a workspace accepts no decisions. The server sends those
// workspaces with the inbox (GET /auth/me/review), and rejects a decision in one
// of them. A line has the fact and no way to buy (lib/serverError.ts has the
// reason).
import type { ReadOnlyWorkspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { t } from "@neokapi/i18n-react/runtime";
import { useState } from "react";
import { Pressable, Text, useWindowDimensions, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { readOnlyText, type ReadOnly } from "../lib/readOnly";
import { LARGE_TEXT, useLargeText } from "../lib/textScale";

/** Why, as a sentence that starts with the name of the workspace. */
function readOnlyFact({ reason, workspace_name: name }: ReadOnlyWorkspace): string {
  switch (reason) {
    case "trial_offered":
      return t("{name} is read-only, because its trial has not started.", { name });
    case "trial_ended":
      return t("{name} is read-only, because its trial has ended.", { name });
    case "no_subscription":
      return t("{name} is read-only, because it has no plan.", { name });
    case "too_many_editors":
      return t("{name} is read-only, because it has too many editors.", { name });
    default:
      return t("{name} is read-only, because its plan has ended.", { name });
  }
}

/** The height of a line of small text, and of the lock on it, before the text scale. */
const LINE = 20;
const LOCK = 16;

/** The lock on the first line of the text beside it, at every text size. */
function Lock({ scale }: { scale: number }) {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View className="justify-center" style={{ height: LINE * scale }}>
      <Ionicons name="lock-closed-outline" size={LOCK * scale} color={String(muted)} />
    </View>
  );
}

/**
 * The workspaces that accept no decisions, above what waits in them. At a large
 * text size a line has the short sentence, and a tap opens the long one.
 */
export function ReadOnlyLines({
  workspaces,
  named,
}: {
  workspaces?: ReadOnlyWorkspace[];
  /** The list has more than one workspace, so the short sentence has the name too. */
  named: boolean;
}) {
  return workspaces?.map((w) => <ReadOnlyLine key={w.workspace} workspace={w} named={named} />);
}

function ReadOnlyLine({ workspace: w, named }: { workspace: ReadOnlyWorkspace; named: boolean }) {
  const { fontScale } = useWindowDimensions();
  const { large } = useLargeText();
  const [open, setOpen] = useState(false);
  const short = large && !open;
  return (
    <Pressable
      testID={`read-only-${w.workspace}`}
      accessible
      accessibilityRole={large ? "button" : "text"}
      accessibilityState={large ? { expanded: open } : undefined}
      disabled={!large}
      onPress={() => setOpen((o) => !o)}
      className="mx-4 mb-4 flex-row items-start gap-2"
    >
      <Lock scale={fontScale} />
      <View className="flex-1">
        {short && named ? (
          <Text translate="no" className="text-foreground text-sm font-semibold">
            {w.workspace_name}
          </Text>
        ) : null}
        <Text className="text-muted-foreground text-sm">
          {short ? readOnlyText(w) : `${readOnlyFact(w)} ${t("You can still read everything.")}`}
        </Text>
      </View>
    </Pressable>
  );
}

/**
 * Why the buttons of a card take no press: a line above them. It keeps its place
 * while the card scrolls, so it grows less than the texts, and the card keeps the
 * room.
 */
export function ReadOnlyNote({ readOnly }: { readOnly: ReadOnly }) {
  const scale = Math.min(useWindowDimensions().fontScale, LARGE_TEXT);
  return (
    <View
      testID="read-only-note"
      accessible
      className="flex-row items-start justify-center gap-1.5 px-5 pt-2"
    >
      <Lock scale={scale} />
      <Text className="text-muted-foreground shrink text-sm" maxFontSizeMultiplier={LARGE_TEXT}>
        {readOnlyText(readOnly)}
      </Text>
    </View>
  );
}
