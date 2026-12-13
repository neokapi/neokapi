// The rules of the choice (options, URL normalising) are tested with the
// shared module in packages/bowrain-client/tests/server.test.ts. These cover
// where the app keeps the choice.
import * as SecureStore from "expo-secure-store";

import { defaultServerUrl } from "../lib/config";
import { currentServer, loadServerChoice, setServerChoice } from "../lib/serverChoice";

describe("server choice", () => {
  it("keeps a chosen server across a restart and forgets it on reset", async () => {
    await setServerChoice("bowrain.example.com");
    expect(currentServer()).toBe("https://bowrain.example.com");
    expect(await SecureStore.getItemAsync("bowrain.server")).toBe("https://bowrain.example.com");

    await loadServerChoice();
    expect(currentServer()).toBe("https://bowrain.example.com");

    await setServerChoice(null);
    expect(currentServer()).toBe(defaultServerUrl);
    expect(await SecureStore.getItemAsync("bowrain.server")).toBeNull();
  });

  it("stores nothing when the choice is the default", async () => {
    await setServerChoice(defaultServerUrl);
    expect(currentServer()).toBe(defaultServerUrl);
    expect(await SecureStore.getItemAsync("bowrain.server")).toBeNull();
  });
});
