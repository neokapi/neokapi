import { coordinatesFromServer, type ReviewCoordinates } from "@neokapi/bowrain-client";
import { withTestProviders } from "./testProviders";
import { IPAD, PHONE, resizeTo } from "./window";
import { fireEvent, render, screen } from "@testing-library/react-native";
import { Alert } from "react-native";

import CoordinatesScreen from "../app/[ws]/[project]/coordinates";

jest.mock("expo-router", () => ({
  router: { push: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({ ws: "ws", project: "p" }),
}));

const mockMap = jest.fn<Promise<ReviewCoordinates>, unknown[]>();
const mockConfirm = jest.fn<Promise<void>, unknown[]>();
const mockPermissions = jest.fn();
jest.mock("../lib/auth", () => ({
  useAuth: () => {
    const client = {
      reviewCoordinates: (...a: unknown[]) => mockMap(...a),
      confirmCoordinates: (...a: unknown[]) => mockConfirm(...a),
      permissions: (...a: unknown[]) => mockPermissions(...a),
      with: () => client,
    };
    return { client };
  },
}));

const map = (changed: boolean) =>
  coordinatesFromServer({
    stream: "main",
    coordinates: {
      source_language: "en",
      target_languages: ["nb"],
      confirmed: true,
      confirmed_by: "u-ada",
      confirmed_by_name: "Ada",
      changes: changed
        ? [
            {
              kind: "point_added",
              collection: "neokapi-mobile",
              coordinates: { product: "neokapi", channel: "mobile" },
            },
            {
              kind: "point_removed",
              collection: "neokapi-demos",
              coordinates: { product: "neokapi", channel: "demos" },
            },
          ]
        : [],
      changed: changed ? 2 : 0,
    },
    cells: [
      {
        product: "neokapi",
        channel: "docs",
        collections: [
          {
            name: "neokapi-docs",
            coordinates: { product: "neokapi", channel: "docs" },
            voice: "neokapi documentation",
            blocks: 18420,
            coverage: { nb: 0.4 },
          },
        ],
        blocks: 18420,
        voices: ["neokapi documentation"],
        coverage: { nb: 0.4 },
      },
      {
        product: "neokapi",
        channel: "mobile",
        collections: [{ name: "neokapi-mobile", blocks: 412 }],
        blocks: 412,
        voices: [],
        coverage: { nb: 0 },
        changes: changed ? ["point_added"] : [],
      },
      {
        product: "bowrain",
        channel: "app",
        collections: [{ name: "bowrain-app", blocks: 3576 }],
        blocks: 3576,
        voices: ["bowrain platform"],
        coverage: { nb: 1 },
      },
    ],
  });

describe("your content in context", () => {
  beforeEach(() => {
    jest.clearAllMocks();
    mockPermissions.mockResolvedValue({ permissions: ["review", "manage_project"] });
  });

  it("lists what changed as chips and draws the cells as tiles", async () => {
    mockMap.mockResolvedValue(map(true));
    await render(withTestProviders(<CoordinatesScreen />));
    expect(await screen.findByText("Since Ada confirmed")).toBeTruthy();
    expect(
      screen.getByText(
        "Check which products, channels and languages your content belongs to. They determine the rules, terms and voice that apply to it.",
      ),
    ).toBeTruthy();
    expect(screen.getByText("New: neokapi / mobile")).toBeTruthy();
    expect(screen.getByText("Removed: neokapi / demos")).toBeTruthy();
    expect(screen.getByTestId("coordinates-removed")).toBeTruthy();
    expect(screen.getByText("neokapi / demos · neokapi-demos")).toBeTruthy();
    expect(screen.getByLabelText("neokapi docs, 18420 blocks, 40% approved")).toBeTruthy();
    expect(screen.getByLabelText("neokapi mobile, 412 blocks, 0% approved, New")).toBeTruthy();
    expect(screen.getByLabelText("bowrain app, 3576 blocks, 100% approved")).toBeTruthy();
    expect(screen.getByText("Shade: share approved in Norwegian Bokmål")).toBeTruthy();
  });

  it("zooms into a product, opens a tile's collections, and zooms out", async () => {
    mockMap.mockResolvedValue(map(false));
    // Wide enough for the small product to have its name above its tiles.
    await resizeTo(IPAD);
    await render(withTestProviders(<CoordinatesScreen />));
    // Zoomed out, a tile zooms into its product rather than opening.
    await fireEvent.press(await screen.findByTestId("coordinates-tile-neokapi-docs"));
    expect(screen.queryByTestId("coordinates-cell-detail")).toBeNull();
    expect(screen.getByTestId("coordinates-zoom-out")).toBeTruthy();
    expect(screen.queryByTestId("coordinates-tile-bowrain-app")).toBeNull();
    expect(screen.getByLabelText("docs, 18420 blocks, 40% approved")).toBeTruthy();

    await fireEvent.press(screen.getByTestId("coordinates-tile-neokapi-docs"));
    expect(screen.getByTestId("coordinates-cell-detail")).toBeTruthy();
    expect(screen.getByText("neokapi-docs")).toBeTruthy();
    expect(screen.getByText("40%")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("coordinates-cell-close"));
    expect(screen.queryByTestId("coordinates-cell-detail")).toBeNull();

    await fireEvent.press(screen.getByTestId("coordinates-zoom-out"));
    expect(screen.getByTestId("coordinates-tile-bowrain-app")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("coordinates-product-bowrain"));
    expect(screen.queryByTestId("coordinates-tile-neokapi-docs")).toBeNull();
    await resizeTo(PHONE);
  });

  it("confirms the changes after asking, and offers nothing when settled", async () => {
    mockMap.mockResolvedValue(map(true));
    mockConfirm.mockResolvedValue();
    const alert = jest.spyOn(Alert, "alert").mockImplementation((_t, _m, buttons) => {
      buttons?.find((b) => b.style !== "cancel")?.onPress?.();
    });
    await render(withTestProviders(<CoordinatesScreen />));
    await fireEvent.press(await screen.findByTestId("coordinates-confirm"));
    expect(alert).toHaveBeenCalled();
    expect(mockConfirm).toHaveBeenCalledWith({ workspace: "ws", project: "p" });

    mockMap.mockResolvedValue(map(false));
    await render(withTestProviders(<CoordinatesScreen />));
    expect(await screen.findByText("Nothing changed since the last confirmation.")).toBeTruthy();
    expect(screen.queryByTestId("coordinates-confirm")).toBeNull();
  });

  it("lets the confirm label wrap in a button that grows, at a large text size", async () => {
    // The test renderer's text scale is 2, a large size: a pill would clip
    // the wrapped label's first and last letters, so the corners round less.
    mockMap.mockResolvedValue(map(true));
    await render(withTestProviders(<CoordinatesScreen />));
    const button = await screen.findByTestId("coordinates-confirm");
    expect(button.props.className).toContain("rounded-3xl");
    expect(button.props.className).not.toContain("rounded-full");
    expect(screen.getByText("Confirm").props.className).toContain("text-center");
  });
});
