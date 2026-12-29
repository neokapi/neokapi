// The stamps of a card under the finger: one for each decision that the card
// offers, and none for a decision that it does not offer.
import { render, screen } from "@testing-library/react-native";
import { Text } from "react-native";

import { SwipeCard } from "../components/SwipeCard";

// Gestures and animations run on the native side. The card is drawn at rest.
jest.mock("react-native-gesture-handler", () => ({
  GestureDetector: (p: { children: unknown }) => p.children,
  usePanGesture: () => ({}),
}));
jest.mock("react-native-reanimated", () => {
  const { View } = require("react-native");
  return {
    __esModule: true,
    default: { View },
    Extrapolation: { CLAMP: "clamp" },
    interpolate: () => 0,
    useAnimatedReaction: () => {},
    useAnimatedStyle: () => ({}),
    useReducedMotion: () => false,
    useSharedValue: (value: unknown) => ({ value }),
    withSpring: (value: unknown) => value,
    withTiming: (value: unknown) => value,
  };
});
jest.mock("react-native-worklets", () => ({ scheduleOnRN: () => {} }));

const show = (canApprove: boolean, canReject: boolean) =>
  render(
    <SwipeCard canApprove={canApprove} canReject={canReject} onAction={() => {}}>
      <Text>card</Text>
    </SwipeCard>,
  );

/** A stamp is hidden from assistive technology, so it is looked up with the hidden ones. */
const stamp = (name: string) => screen.queryByTestId(name, { includeHiddenElements: true });

it("has a stamp for each decision that the card offers", async () => {
  await show(true, true);
  expect(stamp("stamp-approve")).not.toBeNull();
  expect(stamp("stamp-reject")).not.toBeNull();
});

it("has no stamp for a decision that the card does not offer", async () => {
  await show(false, true);
  expect(stamp("stamp-approve")).toBeNull();
  expect(stamp("stamp-reject")).not.toBeNull();
  await screen.unmount();

  await show(true, false);
  expect(stamp("stamp-approve")).not.toBeNull();
  expect(stamp("stamp-reject")).toBeNull();
});
