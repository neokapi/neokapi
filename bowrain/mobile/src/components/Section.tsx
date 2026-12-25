import type { ReactNode } from "react";
import { Text, View } from "react-native";

/** A titled part of a sheet. */
export function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <View className="gap-2">
      <Text className="text-muted-foreground text-xs font-semibold uppercase">{title}</Text>
      {children}
    </View>
  );
}
