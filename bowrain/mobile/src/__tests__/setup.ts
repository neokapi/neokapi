// Test doubles for the native modules the units under test reach. The server
// is never mocked here: the tests that need one pass a client with a fetch of
// their own.
const mockStore = new Map<string, string>();

jest.mock("expo-secure-store", () => ({
  getItem: (k: string) => mockStore.get(`secure:${k}`) ?? null,
  getItemAsync: async (k: string) => mockStore.get(`secure:${k}`) ?? null,
  setItemAsync: async (k: string, v: string) => void mockStore.set(`secure:${k}`, v),
  deleteItemAsync: async (k: string) => void mockStore.delete(`secure:${k}`),
}));

jest.mock("expo-sqlite/kv-store", () => ({
  __esModule: true,
  default: {
    getItem: async (k: string) => mockStore.get(k) ?? null,
    setItem: async (k: string, v: string) => void mockStore.set(k, v),
    removeItem: async (k: string) => void mockStore.delete(k),
    getItemSync: (k: string) => mockStore.get(k) ?? null,
    setItemSync: (k: string, v: string) => void mockStore.set(k, v),
    removeItemSync: (k: string) => mockStore.delete(k),
    getAllKeysSync: () => [...mockStore.keys()],
  },
}));

jest.mock("expo-sqlite", () => ({
  openDatabaseSync: () => ({ execSync: () => undefined, execAsync: async () => undefined }),
}));

// The config of a build has the shapes of the answers (app.config.ts).
jest.mock("expo-constants", () => {
  const actual = jest.requireActual("expo-constants");
  const { default: constants } = actual;
  const expoConfig = { ...constants.expoConfig, extra: { answerShapes: "of these tests" } };
  return { ...actual, __esModule: true, default: { ...constants, expoConfig } };
});

jest.mock("expo-haptics", () => ({
  notificationAsync: async () => undefined,
  impactAsync: async () => undefined,
  selectionAsync: async () => undefined,
  NotificationFeedbackType: { Success: "success" },
  ImpactFeedbackStyle: { Medium: "medium" },
}));

jest.mock("expo-network", () => ({
  addNetworkStateListener: () => ({ remove: () => undefined }),
  getNetworkStateAsync: async () => ({
    type: "WIFI",
    isConnected: true,
    isInternetReachable: true,
  }),
  NetworkStateType: { WIFI: "WIFI", CELLULAR: "CELLULAR" },
}));

jest.mock("expo-localization", () => ({
  getLocales: () => [{ languageCode: "en", languageTag: "en-US" }],
}));

// Animations run on the native side. In a test a view is drawn at its end
// state, and a value that is animated holds its last value.
jest.mock("react-native-reanimated", () => {
  const React = require("react");
  const { View } = require("react-native");
  const drawn = ({ entering: _entering, exiting: _exiting, ...props }: Record<string, unknown>) =>
    React.createElement(View, props);
  const entry: Record<string, () => unknown> = { delay: () => entry, duration: () => entry };
  return {
    __esModule: true,
    default: { View: drawn },
    FadeIn: entry,
    FadeInDown: entry,
    FadeOut: entry,
    useSharedValue: (value: unknown) => React.useRef({ value }).current,
    useAnimatedStyle: (style: () => object) => style(),
    withTiming: (value: unknown) => value,
    Easing: { linear: undefined },
  };
});

// The WebView is a native view; tests read the props it was given.
jest.mock("react-native-webview", () => {
  const React = require("react");
  const { View } = require("react-native");
  const WebView = React.forwardRef((props: Record<string, unknown>, ref: unknown) => {
    React.useImperativeHandle(ref, () => ({ injectJavaScript: jest.fn() }));
    return React.createElement(View, {
      testID: props.testID,
      onMessage: props.onMessage,
      injectedJavaScript: props.injectedJavaScript,
      accessibilityLabel: JSON.stringify((props.source as { uri?: string })?.uri ?? ""),
    });
  });
  return { WebView };
});

// A test runs in the window of a phone. The double React Native ships is 750
// points wide, which is a window with two columns here; a test of that layout
// sets the width it means (window.ts).
{
  const { Dimensions } = require("react-native");
  Dimensions.set({ window: { ...Dimensions.get("window"), width: 390, height: 844 } });
}

// The app activates its dictionary before the first render, and a screen reads
// the active locale to format dates and numbers. Tests start the same way: the
// device above prefers English, so the source text is active.
require("../lib/translations");
