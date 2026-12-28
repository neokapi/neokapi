import { expect, it, vi } from "vite-plus/test";
import { initPostHogSurface } from "../analytics/posthog-surface";

it("records no session, also when a surface asks for it", () => {
  const init = vi.fn();
  initPostHogSurface(
    { init, register: vi.fn() },
    {
      key: "phc_test",
      surface: "web-app",
      environment: "test",
      init: { disable_session_recording: false },
    },
  );
  expect(init.mock.calls[0][1]).toMatchObject({ disable_session_recording: true });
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
