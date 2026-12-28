// The states every screen shares: data on the phone, loading, not on the
// phone, failed. And the one line that is shown while there is no connection.
import { ApiError } from "@neokapi/bowrain-client";
import { onlineManager, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react-native";
import { useEffect } from "react";
import { Text } from "react-native";

import { Cell, Section } from "../components/Grouped";
import { QueryState } from "../components/List";
import { OfflineFrame } from "../components/OfflineLine";
import { OnlineOnly } from "../components/OnlineOnly";
import { LOG_KEY, type LoggedDecision } from "../lib/decisions";
import { combineReads, readStateOf, useReadState } from "../lib/readState";
import { useNoteShown } from "../lib/shownData";
import { createTestQueryClient, withTestProviders } from "./testProviders";

const setOnline = (online: boolean) => act(async () => onlineManager.setOnline(online));

beforeEach(() => onlineManager.setOnline(true));
afterAll(() => onlineManager.setOnline(true));

describe("readStateOf", () => {
  const failed = new TypeError("Network request failed");
  const busy = new ApiError(503, "busy", {});
  const gone = new ApiError(404, "gone", {});

  it.each([
    ["no data, online", { data: undefined, error: null }, true, "loading"],
    ["no data, offline", { data: undefined, error: null }, false, "away"],
    ["no data, the request failed", { data: undefined, error: failed }, true, "failed"],
    ["no data, the request failed, now offline", { data: undefined, error: failed }, false, "away"],
    ["data, online", { data: [], error: null }, true, "ready"],
    ["data, offline", { data: [], error: null }, false, "ready"],
    ["data, the refresh failed", { data: [], error: busy }, true, "ready"],
    ["data, the server refused the refresh", { data: [], error: gone }, true, "failed"],
    [
      "the data of another view, online",
      { data: [], error: null, isPlaceholderData: true },
      true,
      "loading",
    ],
    [
      "the data of another view, offline",
      { data: [], error: null, isPlaceholderData: true },
      false,
      "away",
    ],
  ] as const)("%s", (_name, query, online, state) => {
    expect(readStateOf(query, online)).toBe(state);
  });

  it("waits for the data kept on the phone before it calls anything missing", () => {
    expect(readStateOf({ data: undefined, error: null }, false, true)).toBe("loading");
  });

  it("combines the reads of one screen: a missing part comes before a ready one", () => {
    expect(combineReads("ready", "ready")).toBe("ready");
    expect(combineReads("ready", "loading")).toBe("loading");
    expect(combineReads("loading", "away")).toBe("away");
    expect(combineReads("away", "failed")).toBe("failed");
  });
});

let load: () => Promise<string>;
let qc: QueryClient;

/** A screen that reads one thing, the way every screen does. */
function Guide() {
  qc = useQueryClient();
  const query = useQuery({ queryKey: ["guide"], queryFn: () => load(), retry: false });
  const read = useReadState(query);
  return (
    <>
      <Text>{`request: ${query.status}`}</Text>
      {read === "ready" ? <Text>{query.data}</Text> : <QueryState query={query} shape="document" />}
    </>
  );
}

const loading = () => screen.queryAllByLabelText("Loading");

describe("a screen", () => {
  it("shows a skeleton while the first answer is on its way", async () => {
    load = () => new Promise(() => undefined);
    await render(withTestProviders(<Guide />));
    expect(loading()).toHaveLength(1);
    expect(screen.getByTestId("loading-document")).toBeTruthy();
    expect(screen.queryByText("Not on this device")).toBeNull();
  });

  it("shows no skeleton for what is not on the phone, and loads it once there is a connection", async () => {
    await setOnline(false);
    load = async () => "The guide";
    await render(withTestProviders(<Guide />));
    expect(await screen.findByText("Not on this device")).toBeTruthy();
    expect(loading()).toHaveLength(0);

    await setOnline(true);
    expect(await screen.findByText("The guide")).toBeTruthy();
    expect(screen.queryByText("Not on this device")).toBeNull();
  });

  it("keeps the data it has when a refresh fails", async () => {
    load = async () => "The guide";
    await render(withTestProviders(<Guide />));
    await screen.findByText("The guide");
    load = () => Promise.reject(new TypeError("Network request failed"));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["guide"] })));
    await screen.findByText("request: error");
    expect(screen.getByText("The guide")).toBeTruthy();
    expect(screen.queryByText("Try again")).toBeNull();
  });

  it("offers a retry when the request failed", async () => {
    load = () => Promise.reject(new ApiError(503, "busy", {}));
    await render(withTestProviders(<Guide />));
    const again = await screen.findByText("Try again");
    load = async () => "The guide";
    await fireEvent.press(again);
    expect(await screen.findByText("The guide")).toBeTruthy();
  });

  it("drops the data of something the server no longer shares", async () => {
    load = async () => "The guide";
    await render(withTestProviders(<Guide />));
    await screen.findByText("The guide");
    load = () => Promise.reject(new ApiError(403, "no", {}));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["guide"] })));
    expect(await screen.findByText("This is gone, or you do not have access to it.")).toBeTruthy();
    expect(screen.queryByText("The guide")).toBeNull();
  });
});

function Shown({ at }: { at: number }) {
  useNoteShown(at);
  return <Text>Content</Text>;
}

const today = (h: number, m: number) => new Date().setHours(h, m, 0, 0);
/** The time as it is shown. The matcher reads every space as a plain one. */
const time = (at: number) =>
  new Intl.DateTimeFormat("en-US", { hour: "2-digit", minute: "2-digit" })
    .format(at)
    .replace(/\s/g, " ");
const logged = (id: string, phase: LoggedDecision["phase"]) =>
  ({ vars: { id }, phase }) as unknown as LoggedDecision;

/** Decisions in the log, as the deck leaves them. */
function Log({ entries }: { entries: LoggedDecision[] }) {
  const client = useQueryClient();
  useEffect(() => void client.setQueryData(LOG_KEY, entries), [client, entries]);
  return null;
}

describe("the offline line", () => {
  it("takes no place while there is a connection", async () => {
    await render(
      withTestProviders(
        <OfflineFrame>
          <Shown at={today(0, 1)} />
        </OfflineFrame>,
      ),
    );
    expect(screen.queryByTestId("offline-line")).toBeNull();
    await setOnline(false);
    expect(screen.getByTestId("offline-line")).toBeTruthy();
    await setOnline(true);
    await waitFor(() => expect(screen.queryByTestId("offline-line")).toBeNull());
  });

  it("gives the time of the oldest data on the screen", async () => {
    await setOnline(false);
    await render(
      withTestProviders(
        <OfflineFrame>
          <Shown at={today(0, 9)} />
          <Shown at={today(0, 4)} />
        </OfflineFrame>,
      ),
    );
    expect(screen.getByText(`Offline · updated ${time(today(0, 4))}`)).toBeTruthy();
  });

  it("gives the day for data from another day", async () => {
    await setOnline(false);
    const at = Date.now() - 3 * 24 * 60 * 60 * 1000;
    await render(
      withTestProviders(
        <OfflineFrame>
          <Shown at={at} />
        </OfflineFrame>,
      ),
    );
    const day = new Intl.DateTimeFormat("en-US", { day: "numeric", month: "short" }).format(at);
    expect(screen.getByText(`Offline · updated ${day}`)).toBeTruthy();
  });

  it("counts the decisions that wait to be sent", async () => {
    await setOnline(false);
    const client = createTestQueryClient();
    const entries = [logged("a", "queued"), logged("b", "queued"), logged("c", "done")];
    await render(
      withTestProviders(
        <OfflineFrame>
          <Log entries={entries} />
        </OfflineFrame>,
        client,
      ),
    );
    expect(await screen.findByText("Offline · 2 to send")).toBeTruthy();
  });

  it("leaves its place to the bar with Undo", async () => {
    await setOnline(false);
    const entries = [logged("a", "held")];
    await render(
      withTestProviders(
        <OfflineFrame>
          <Log entries={entries} />
        </OfflineFrame>,
      ),
    );
    await waitFor(() => expect(screen.queryByTestId("offline-line")).toBeNull());
  });
});

describe("controls that need a connection", () => {
  it("gives the reason in their place while there is none", async () => {
    await render(
      withTestProviders(
        <OnlineOnly>
          <Text>Save</Text>
        </OnlineOnly>,
      ),
    );
    expect(screen.getByText("Save")).toBeTruthy();
    await setOnline(false);
    expect(screen.queryByText("Save")).toBeNull();
    expect(screen.getByText("Needs a connection")).toBeTruthy();
    await setOnline(true);
    expect(screen.getByText("Save")).toBeTruthy();
  });

  it("switches off the rows of a section that saves to the server", async () => {
    const pressed = jest.fn();
    await render(
      withTestProviders(
        <Section header="Languages" needsConnection>
          <Cell testID="row" title="German" onPress={pressed} />
        </Section>,
      ),
    );
    await fireEvent.press(screen.getByTestId("row"));
    expect(pressed).toHaveBeenCalledTimes(1);
    await setOnline(false);
    expect(screen.getByTestId("section-needs-connection")).toBeTruthy();
    await fireEvent.press(screen.getByTestId("row"));
    expect(pressed).toHaveBeenCalledTimes(1);
  });
});
