// Controls that need a connection. Without one, a line with the reason takes
// their place at the same height, so nothing around them moves.
import Ionicons from "@expo/vector-icons/Ionicons";
import type { ReactNode } from "react";
import { Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { useOnline } from "../lib/online";

export function OnlineOnly({
  children,
  className = "min-h-11",
}: {
  children: ReactNode;
  /** The height of the controls, and the space around them. */
  className?: string;
}) {
  const online = useOnline();
  return online ? children : <NeedsConnection className={className} />;
}

export function NeedsConnection({ className = "" }: { className?: string }) {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View
      testID="needs-connection"
      accessible
      className={`bg-muted flex-row items-center justify-center gap-1.5 rounded-xl px-2 ${className}`}
    >
      <Ionicons name="cloud-offline-outline" size={16} color={String(muted)} />
      <Text numberOfLines={1} className="text-muted-foreground shrink text-sm">
        Needs a connection
      </Text>
    </View>
  );
}
