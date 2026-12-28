import type { Meta, StoryObj } from "@storybook/react-vite";
import { AppPage, drawPage } from "../../stories/AppPage";

const meta: Meta<typeof AppPage> = {
  title: "Pages/Home",
  component: AppPage,
  render: drawPage,
  parameters: { layout: "fullscreen" },
};
export default meta;
type Story = StoryObj<typeof AppPage>;

export const EveryProject: Story = { args: { path: "/acme" } };

export const OneProject: Story = { args: { path: "/acme?project=help" } };

export const OneEntry: Story = { args: { path: "/acme/activity/e-push?project=help" } };

export const WhatAnEntryLedTo: Story = {
  args: { path: "/acme/activity/e-context-approved/led-to?project=help" },
};

export const Run: Story = { args: { path: "/acme/runs/run-1?project=help" } };
