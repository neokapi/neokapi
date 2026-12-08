// A run sequence written in Markdown, drawn as the document reads: paragraphs
// with their wrapped lines joined, headings, lists, code, emphasis and links.
// markdownBlocks (@neokapi/kapi-format) reads the Markdown over the text runs
// and keeps every other run in place; those runs draw as RunText draws them,
// placeholders as chips and a paired code's content as marked text.
import { markdownBlocks, type MarkdownInline, type Run } from "@neokapi/kapi-format";
import type { ReactNode } from "react";
import { Linking, Platform, Text, View } from "react-native";

import { IN_PAIR, renderRuns, RunText } from "./RunText";

const MONO = Platform.select({ ios: "Menlo", default: "monospace" });

const SIZES = {
  base: { text: "text-base leading-6", h: ["text-xl", "text-lg", "text-base"] },
  lg: { text: "text-lg leading-7", h: ["text-2xl", "text-xl", "text-lg"] },
} as const;

/** Opens a link the text carries, when it is a web link. */
function openLink(href: string) {
  if (/^https?:\/\//i.test(href)) void Linking.openURL(href).catch(() => undefined);
}

/**
 * The inline nodes. `pair` counts the paired codes open at this point: their
 * ends are atoms, and the text between them reads as marked.
 */
function inlines(
  nodes: readonly MarkdownInline[],
  key: string,
  pair: { depth: number },
): ReactNode[] {
  return nodes.map((node, i) => {
    const k = `${key}-${i}`;
    switch (node.t) {
      case "text":
        return (
          <Text key={k} className={pair.depth > 0 ? IN_PAIR : undefined}>
            {node.text}
          </Text>
        );
      // A nested Text takes the size around it: Uniwind overflows its stack
      // resolving an em size, so none is set.
      case "code":
        return (
          <Text key={k} style={{ fontFamily: MONO }} className="bg-muted">
            {inlines(node.children, k, pair)}
          </Text>
        );
      case "strong":
        return (
          <Text key={k} className="font-semibold">
            {inlines(node.children, k, pair)}
          </Text>
        );
      case "em":
        return (
          <Text key={k} className="italic">
            {inlines(node.children, k, pair)}
          </Text>
        );
      case "link":
        return (
          <Text
            key={k}
            accessibilityRole="link"
            onPress={() => openLink(node.href)}
            className="text-primary underline"
          >
            {inlines(node.children, k, pair)}
          </Text>
        );
      case "run":
        if (node.kind === "pcOpen") {
          pair.depth++;
          return null;
        }
        if (node.kind === "pcClose") {
          pair.depth = Math.max(0, pair.depth - 1);
          return null;
        }
        return <Text key={k}>{renderRuns([node.run], k)}</Text>;
    }
  });
}

export interface MarkdownTextProps {
  runs: readonly Run[];
  size?: "base" | "lg";
  testID?: string;
}

export function MarkdownText({ runs, size = "lg", testID }: MarkdownTextProps) {
  const blocks = markdownBlocks(runs);
  // Text the reader cannot take as Markdown draws as runs.
  if (!blocks) return <RunText runs={runs} size={size} testID={testID} />;
  const sz = SIZES[size];
  const pair = { depth: 0 };
  return (
    <View testID={testID} className="gap-2">
      {blocks.map((block, i) => {
        const k = `b${i}`;
        switch (block.t) {
          case "paragraph":
            return (
              <Text key={k} className={`text-foreground ${sz.text}`}>
                {inlines(block.inlines, k, pair)}
              </Text>
            );
          case "heading":
            return (
              <Text
                key={k}
                accessibilityRole="header"
                className={`text-foreground font-semibold ${sz.h[Math.min(block.level, 3) - 1]}`}
              >
                {inlines(block.inlines, k, pair)}
              </Text>
            );
          case "list":
            return (
              <View key={k} className="gap-1">
                {block.items.map((item, j) => (
                  <View key={`${k}-${j}`} className="flex-row gap-2">
                    <Text className={`text-muted-foreground ${sz.text}`}>
                      {block.ordered ? `${j + 1}.` : "•"}
                    </Text>
                    <Text className={`text-foreground flex-1 ${sz.text}`}>
                      {inlines(item, `${k}-${j}`, pair)}
                    </Text>
                  </View>
                ))}
              </View>
            );
          case "code":
            return (
              <View key={k} className="bg-muted rounded-lg px-3 py-2">
                <Text style={{ fontFamily: MONO }} className="text-foreground text-sm">
                  {inlines(block.inlines, k, pair)}
                </Text>
              </View>
            );
        }
      })}
    </View>
  );
}
