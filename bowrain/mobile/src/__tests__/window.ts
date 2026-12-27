// The window a test runs in, and a turn or a resize of it while a screen is
// drawn. Widths are in points.
import { act } from "@testing-library/react-native";
import { Dimensions } from "react-native";

export const PHONE = { width: 390, height: 844 };
export const IPAD = { width: 834, height: 1210 };
export const IPAD_TURNED = { width: 1210, height: 834 };
/** Half of an iPad in split view. */
export const IPAD_HALF = { width: 600, height: 834 };

export function resizeTo(size: { width: number; height: number }): Promise<void> {
  return act(async () => Dimensions.set({ window: { ...Dimensions.get("window"), ...size } }));
}
