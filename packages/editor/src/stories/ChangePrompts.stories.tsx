import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, within } from "storybook/test";
import { GatePrompt } from "../send/GatePrompt";
import { StalePrompt } from "../send/StalePrompt";

// What a person sees when a change they sent on a translation was refused and
// nothing was written: someone changed the translation after they opened it,
// or the project's checks found problems in their wording. The prompt sits
// inline where the change was made.

const meta: Meta = {
  title: "Editor/Changes/ChangePrompts",
  parameters: { layout: "padded" },
};

export default meta;
type Story = StoryObj;

/** A save over a translation someone else saved, with a link in both versions. */
export const SaveOverAChangedTranslation: Story = {
  render: () => (
    <StalePrompt
      current={{
        rev: "r:3f2a9c0d41b7e5a8",
        text: 'Consultez le <x id="1"/>guide<x id="/1"/> avant de commencer.',
      }}
      locale="fr-FR"
      translation={{
        action: "save",
        language: "French",
        mine: 'Lisez le <x id="1"/>guide<x id="/1"/> avant de commencer.',
      }}
      onReapply={fn()}
      onDiscard={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(await body.findByTestId("stale-current")).toHaveTextContent("Consultez le");
    await expect(body.getByTestId("stale-mine")).toHaveTextContent("Lisez le");
    await expect(body.getByTestId("stale-reapply")).toHaveTextContent("Save my version");
  },
};

/** An approval of wording that changed after the reviewer read it. */
export const ApproveAChangedTranslation: Story = {
  render: () => (
    <StalePrompt
      current={{ rev: "r:91c04be2a7d36f10", text: "Willkommen bei Neokapi!" }}
      locale="de-DE"
      translation={{ action: "establish", language: "German" }}
      onReapply={fn()}
      onDiscard={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(await body.findByTestId("stale-reapply")).toHaveTextContent(
      "Approve this version",
    );
    await expect(body.queryByTestId("stale-mine")).toBeNull();
  },
};

/** A decision on a translation someone removed: there is nothing to decide on. */
export const DecideOnARemovedTranslation: Story = {
  render: () => (
    <StalePrompt
      current={{ rev: "absent" }}
      locale="de-DE"
      translation={{ action: "reject", language: "German" }}
      onReapply={fn()}
      onDiscard={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(body.queryByTestId("stale-reapply")).toBeNull();
    await expect(body.getByTestId("stale-keep")).toHaveTextContent("Close");
  },
};

/** An approval of a translation whose original changed after the reviewer read it. */
export const ApproveBesideAChangedOriginal: Story = {
  render: () => (
    <StalePrompt
      original
      current={{ rev: "r:5d0b7e4418aa2c93", text: "Welcome to Fernwell" }}
      locale="de-DE"
      translation={{ action: "establish", language: "German" }}
      onReapply={fn()}
      onDiscard={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(await body.findByText(/Nothing was decided/)).toBeVisible();
    await expect(body.getAllByRole("button")).toHaveLength(1);
    await expect(body.getByRole("button")).toHaveTextContent("Close");
  },
};

/** A save that uses a word the terms rule out. */
export const SaveUsesARuledOutTerm: Story = {
  render: () => (
    <GatePrompt
      findings={[
        { rule: "terms.vocabulary", message: 'Use "réglages", not "paramètres"', fails: true },
      ]}
      locale="fr-FR"
      translation={{ language: "French", mine: "Ouvrez les paramètres pour changer de langue." }}
      onOverride={fn()}
      onDismiss={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(await body.findByTestId("check-finding")).toHaveTextContent("réglages");
    await expect(body.getByTestId("check-findings-mine")).toHaveTextContent("paramètres");
    await expect(body.getByTestId("findings-override")).toHaveTextContent("Save anyway");
  },
};

/** A save that drops a variable and repeats a link: two findings, codes as chips. */
export const SaveBreaksInlineCodes: Story = {
  render: () => (
    <GatePrompt
      findings={[
        {
          rule: "placeholders.integrity",
          message:
            'Non-deletable Placeholder span "code:variable" is missing from target (1 missing)',
          fails: true,
        },
        {
          rule: "placeholders.integrity",
          message: 'Non-cloneable Opening span "link:hyperlink" was duplicated in target (1 extra)',
          fails: true,
        },
      ]}
      locale="de-DE"
      translation={{
        language: "German",
        mine: 'Lesen Sie den <x id="1"/>Leitfaden<x id="/1"/> und den <x id="1"/>Leitfaden<x id="/1"/>.',
      }}
      onOverride={fn()}
      onDismiss={fn()}
    />
  ),
  play: async ({ canvasElement }) => {
    const body = within(canvasElement);
    await expect(await body.findAllByTestId("check-finding")).toHaveLength(2);
  },
};
