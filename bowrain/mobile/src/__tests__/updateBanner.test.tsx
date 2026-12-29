// A new version waits for a connection, because one whose answers have other
// shapes has to read everything again: the offer to restart is not shown, and the
// app does not restart by itself.
import { onlineManager } from "@tanstack/react-query";
import { act, render, screen } from "@testing-library/react-native";
import { Text } from "react-native";
import { SafeAreaProvider } from "react-native-safe-area-context";

import { QueryProvider } from "../components/QueryProvider";

let mockBusy: () => boolean = () => false;
jest.mock("../lib/appUpdates", () => {
  const actual = jest.requireActual("../lib/appUpdates");
  return {
    ...actual,
    loadUpdates: () => null,
    useUpdateReady: () => true,
    createUpdateController: (opts: { isBusy: () => boolean }) => {
      mockBusy = opts.isBusy;
      return actual.createUpdateController(opts);
    },
  };
});
// Without the collection timers, which would keep the test process alive.
jest.mock("../lib/queryClient", () => ({
  ...jest.requireActual("../lib/queryClient"),
  createQueryClient: () => {
    const c = jest.requireActual("../lib/queryClient").createQueryClient();
    c.setDefaultOptions({ queries: { gcTime: Infinity }, mutations: { gcTime: Infinity } });
    return c;
  },
}));
jest.mock("../lib/auth", () => ({
  useAuth: () => ({ ready: true, client: {}, session: null, run: 0, ended: null }),
}));

afterEach(() => onlineManager.setOnline(true));

it("restarts into a new version only while there is a connection", async () => {
  await render(
    <SafeAreaProvider
      initialMetrics={{
        frame: { x: 0, y: 0, width: 390, height: 844 },
        insets: { top: 47, left: 0, right: 0, bottom: 34 },
      }}
    >
      <QueryProvider>
        <Text>App</Text>
      </QueryProvider>
    </SafeAreaProvider>,
  );
  expect(screen.getByTestId("update-restart")).toBeTruthy();
  expect(mockBusy()).toBe(false);
  await act(async () => onlineManager.setOnline(false));
  expect(screen.queryByTestId("update-restart")).toBeNull();
  expect(mockBusy()).toBe(true);
  await act(async () => onlineManager.setOnline(true));
  expect(screen.getByTestId("update-restart")).toBeTruthy();
});
