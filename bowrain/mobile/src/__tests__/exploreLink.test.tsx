import { fireEvent, render, screen } from "@testing-library/react-native";
import { Linking, Share } from "react-native";

import "../lib/i18n";
import { redirectSystemPath } from "../app/+native-intent";
import { ShareActions } from "../components/explore/ShareActions";
import {
  appPathForLink,
  clearHeldLink,
  documentLinkOf,
  exploreLink,
  heldLink,
  holdLink,
  webLinkOf,
} from "../lib/exploreLink";

jest.mock("../lib/auth", () => ({
  useAuth: () => ({ session: { serverUrl: "https://app.bowrain.cloud", accessToken: "t" } }),
}));

beforeEach(() => clearHeldLink());

describe("Explore links", () => {
  it("opens a block's web link on the block's page in the Explore tab", () => {
    expect(
      appPathForLink(
        "https://app.bowrain.cloud/acme/context/explorer?project=p-1&view=focus&node=block%3Ak1_abc",
      ),
    ).toBe("/explore/acme/p-1/node?ref=block%3Ak1_abc");
  });

  it("opens a link with no node on the project's default place", () => {
    expect(appPathForLink("/acme/context/explorer?project=p-1")).toBe(
      "/explore/acme/p-1/node?ref=point%3A",
    );
  });

  it("round-trips every page's link through the app path", () => {
    const link = exploreLink("https://app.bowrain.cloud", {
      workspace: "acme",
      project: "p",
      node: { kind: "decision", id: "docs/a.md/u1/fr" },
    });
    expect(appPathForLink(link)).toBe(
      `/explore/acme/p/node?ref=${encodeURIComponent("decision:docs/a.md/u1/fr")}`,
    );
  });

  it("opens a block's document on the web, in the browser", () => {
    expect(
      documentLinkOf("https://h/acme/context/explorer?project=p&view=focus&node=block%3Ak"),
    ).toBe("https://h/acme/context/explorer?project=p&view=focus&node=block%3Ak&web=1&doc=1");
  });

  it("marks the Open on web link so the association file leaves it to the browser", () => {
    expect(webLinkOf("https://h/acme/context/explorer?project=p")).toBe(
      "https://h/acme/context/explorer?project=p&web=1",
    );
  });
});

describe("incoming links", () => {
  it("rewrites an Explore link and holds it for after sign-in", () => {
    const out = redirectSystemPath({
      path: "https://app.bowrain.cloud/acme/context/explorer?project=p&view=focus&node=term:c1",
      initial: true,
    });
    expect(out).toBe("/explore/acme/p/node?ref=concept%3Ac1");
    expect(heldLink()).toBe(out);
  });

  it("passes the sign-in redirect and other links through untouched", () => {
    const callback = "bowrain://auth/callback?code=x&state=y";
    expect(redirectSystemPath({ path: callback, initial: false })).toBe(callback);
    expect(redirectSystemPath({ path: "/workspaces", initial: false })).toBe("/workspaces");
    expect(heldLink()).toBeUndefined();
  });

  it("lets a held link lapse", () => {
    holdLink("/explore/a/p/node?ref=point%3A", 0);
    expect(heldLink(60_000)).toBe("/explore/a/p/node?ref=point%3A");
    expect(heldLink(11 * 60_000)).toBeUndefined();
  });
});

describe("Share and Open on web", () => {
  it("shares the page's web link and opens it in the browser", async () => {
    const share = jest
      .spyOn(Share, "share")
      .mockResolvedValue({ action: "sharedAction", activityType: undefined });
    const open = jest.spyOn(Linking, "openURL").mockResolvedValue(undefined);
    await render(
      <ShareActions ws="acme" project="p" node={{ kind: "block", id: "k1" }} title="Hello" />,
    );
    const link =
      "https://app.bowrain.cloud/acme/context/explorer?project=p&view=focus&node=block%3Ak1";

    await fireEvent.press(screen.getByLabelText("Share"));
    expect(share).toHaveBeenCalledWith({ url: link, title: "Hello" });

    await fireEvent.press(screen.getByLabelText("Open on web"));
    expect(open).toHaveBeenCalledWith(`${link}&web=1`);
  });
});
