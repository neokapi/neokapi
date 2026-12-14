/**
 * React Native source through the extractor and the transform. The two must
 * find the same blocks and key them the same way with no componentMap, which
 * is what the built-in `react-native` manifest gives them.
 */
import { describe, expect, it } from "vite-plus/test";
import { flattenRuns, sourceRuns } from "@neokapi/kapi-format";

import { extractDocument } from "../src/extract/walker.ts";
import { transform } from "../src/plugin/transform.ts";

const screen = `
import { Button, Pressable, Text, TextInput, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";

export default function Server({ host }: { host: string }) {
  return (
    <View>
      <Text accessibilityRole="header">Server</Text>
      <Text>You are signed in to <Text className="font-semibold">{host}</Text>.</Text>
      <TextInput accessibilityLabel="Server address" accessibilityHint="Opens the keyboard" placeholder="Address" />
      <Pressable accessibilityLabel={t("Use this server")}>
        <Text>Use this server</Text>
      </Pressable>
      <Button title="Cancel" onPress={() => {}} />
    </View>
  );
}
`;

function blocks() {
  const doc = extractDocument(screen, { filename: "server.tsx" });
  return (doc?.blocks ?? []).map((b) => ({ hash: b.hash, text: flattenRuns(sourceRuns(b)) }));
}

describe("React Native source", () => {
  it("extracts the text of <Text>, the placeholder, the title and the accessibility props", () => {
    const texts = blocks().map((b) => b.text);
    expect(texts).toEqual(
      expect.arrayContaining([
        "Server",
        "Server address",
        "Opens the keyboard",
        "Address",
        "Use this server",
        "Cancel",
      ]),
    );
  });

  it("keeps a nested <Text> inside its sentence as a paired code", () => {
    const sentence = blocks().find((b) => b.text.startsWith("You are signed in to"));
    expect(sentence?.text).toMatch(/^You are signed in to \{=m\d+\}\{host\}\{\/=m\d+\}\.$/);
  });

  it("extracts nothing from the views that only hold other components", () => {
    // One block per string above: none for View or Pressable themselves.
    expect(blocks()).toHaveLength(8);
  });

  it("keys every block the way the transform looks it up", () => {
    const out = transform(screen, "server.tsx", { mode: "runtime" });
    expect(out).not.toBeNull();
    for (const { hash } of blocks()) {
      expect(out!.hashes, `hash ${hash}`).toContain(hash);
    }
  });

  it("leaves a component named Text that is not React Native's to the project", () => {
    const local = `
      import { Text } from "./Text";
      export const A = () => <Text>Label</Text>;
    `;
    const withMap = extractDocument(local, { filename: "a.tsx", componentMap: { Text: "h2" } });
    expect(withMap?.blocks[0]?.properties.jsxPath).toContain("h2");
  });
});
