// The icons of the tab bar on Android. The router draws an `md` icon with
// expo-symbols, an optional peer of its own: without the package it throws when
// the tabs open, on Android alone. These tests run the router's Android code on
// each icon of the tab bar.
import { render } from "@testing-library/react-native";
import { convertMaterialIconNameToImageSource } from "expo-router/build/native-tabs/utils/materialIconConverter.android.js";

import TabsLayout from "../app/(tabs)/_layout";
import { withTestProviders } from "./testProviders";

type Icon = { sf?: unknown; md?: Parameters<typeof convertMaterialIconNameToImageSource>[0] };
const mockIcons: Icon[] = [];

jest.mock("expo-router/native-tabs", () => {
  const { View } = require("react-native");
  const Icon = (props: Icon) => {
    mockIcons.push(props);
    return null;
  };
  const Trigger = Object.assign(View, { Icon, Label: () => null, Badge: () => null });
  return { NativeTabs: Object.assign((p: object) => <View {...p} />, { Trigger }) };
});

jest.mock("../lib/home", () => ({
  ...jest.requireActual("../lib/home"),
  useWaitingCount: () => 0,
}));

it("has an icon for each tab on both platforms, and draws the Android ones", async () => {
  await render(withTestProviders(<TabsLayout />));
  expect(mockIcons).toHaveLength(5);
  for (const { sf, md } of mockIcons) {
    expect(sf).toBeTruthy();
    expect(md).toBeTruthy();
    expect(() => convertMaterialIconNameToImageSource(md!)).not.toThrow();
  }
});
