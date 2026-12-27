import { expect, it, vi } from "vite-plus/test";
import { initPostHogSurface } from "../analytics/posthog-surface";

interface Recording {
  recordHeaders: boolean;
  recordBody: boolean;
  maskAllInputs: boolean;
  maskCapturedNetworkRequestFn(request: object): object;
  maskAttributeFn(name: string, value: string, element?: Element): string;
}

/** The recording settings a surface starts with, when it asks for more than it may. */
function recording(): Recording {
  const init = vi.fn();
  initPostHogSurface(
    { init, register: vi.fn() },
    {
      key: "phc_test",
      surface: "web-app",
      environment: "test",
      init: { session_recording: { maskAllInputs: true, recordHeaders: true, recordBody: true } },
    },
  );
  return init.mock.calls[0][1].session_recording;
}

it("records no body and no header of a request, and keeps the surface's other settings", () => {
  expect(recording()).toMatchObject({
    recordHeaders: false,
    recordBody: false,
    maskAllInputs: true,
  });
});

it("tells of a request only its path, how it went and when", () => {
  const request = {
    name: "https://app.test/api/v1/acme/find?q=merger",
    entryType: "resource",
    initiatorType: "fetch",
    method: "POST",
    status: 200,
    startTime: 10,
    endTime: 30,
    duration: 20,
    timeOrigin: 1,
    timestamp: 11,
    requestHeaders: { authorization: "Bearer 4f1c" },
    requestBody: '{"text":"The merger closes"}',
    responseHeaders: { "set-cookie": "sid=4f1c" },
    responseBody: '{"text":"The merger closes"}',
    aFieldOfALaterVersion: "The merger closes",
  };
  expect(recording().maskCapturedNetworkRequestFn(request)).toEqual({
    name: "https://app.test/api/v1/acme/find",
    entryType: "resource",
    initiatorType: "fetch",
    method: "POST",
    status: 200,
    startTime: 10,
    endTime: 30,
    duration: 20,
    timeOrigin: 1,
    timestamp: 11,
  });
});

it("answers with the path of a page, which the library asks for by name alone", () => {
  expect(
    recording().maskCapturedNetworkRequestFn({ name: "https://app.test/claim/4f1c?from=mail" }),
  ).toEqual({ name: "https://app.test/claim/*" });
});

it("replaces every address of an event with the pattern of its page", () => {
  const init = vi.fn();
  initPostHogSurface(
    { init, register: vi.fn() },
    {
      key: "phc_test",
      surface: "web-app",
      environment: "test",
      pagePattern: () => "/$workspace/content",
    },
  );
  const here = `${window.location.origin}/ada-lovelace/content`;
  const event = {
    event: "$web_vitals",
    properties: {
      $current_url: here,
      $pathname: "/ada-lovelace/content",
      $referrer: "https://github.com/lovelace/merger/pull/5",
      $web_vitals_LCP_event: { $current_url: here, navigationURL: here, value: 12.5 },
      $lib_custom_api_host: "https://app.test/ph",
      path_pattern: "/$workspace/content/",
    },
    $set_once: { $initial_current_url: here },
  };
  const page = `${window.location.origin}/$workspace/content`;
  expect(init.mock.calls[0][1].before_send(event)).toEqual({
    event: "$web_vitals",
    properties: {
      $current_url: page,
      $pathname: "/$workspace/content",
      $referrer: "https://github.com",
      $web_vitals_LCP_event: { $current_url: page, navigationURL: page, value: 12.5 },
      $lib_custom_api_host: "https://app.test/ph",
      path_pattern: "/$workspace/content/",
    },
    $set_once: { $initial_current_url: page },
  });
});
