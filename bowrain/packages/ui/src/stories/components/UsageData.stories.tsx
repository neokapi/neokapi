import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import { Card, TooltipProvider } from "@neokapi/ui-primitives";
import { AppShell } from "../../components/AppShell";
import { ProjectPicker } from "../../components/ProjectPicker";
import { UsageDataQuestion, UsageDataSetting } from "../../components/UsageData";
import { ThemeProvider } from "../../context/ThemeContext";
import { ErrorNotice } from "../../errors/ErrorNotice";

const workspace = {
  id: "ws-1",
  name: "Fernwell",
  slug: "fernwell",
  description: "",
  logo_url: "",
  type: "personal",
  role: "owner",
} as const;

/** The question above a page, as somebody sees it after signing in. */
function OnAPage({ failed }: { failed?: boolean }) {
  const [open, setOpen] = useState(true);
  return (
    <div style={{ width: "100vw", height: "100vh", overflow: "hidden" }}>
      <AppShell
        workspaces={[workspace]}
        activeWorkspace={workspace}
        onSelectWorkspace={fn()}
        place="content"
        tab="documents"
        onOpen={fn()}
        pickerSlot={
          <ProjectPicker
            projects={[{ id: "p-1", name: "Marketing website" }]}
            projectId="p-1"
            onPick={fn()}
          />
        }
        noticeSlot={
          open && (
            <UsageDataQuestion
              onAnswer={() => setOpen(false)}
              onClose={() => setOpen(false)}
              error={
                failed && (
                  <ErrorNotice
                    title="Your answer could not be saved"
                    error={new Error("The server is not reachable")}
                    variant="inline"
                  />
                )
              }
            />
          )
        }
      >
        <p className="p-6 text-sm text-muted-foreground">The page</p>
      </AppShell>
    </div>
  );
}

const meta: Meta<typeof OnAPage> = {
  title: "Components/UsageData",
  component: OnAPage,
  decorators: [
    (Story) => (
      <ThemeProvider>
        <TooltipProvider>
          <Story />
        </TooltipProvider>
      </ThemeProvider>
    ),
  ],
  parameters: { layout: "fullscreen" },
};

export default meta;
type Story = StoryObj<typeof OnAPage>;

/** Both answers have the same weight, and the page below stays in reach. */
export const Question: Story = {};

/** The answer did not reach the server, so the question stays. */
export const NotSaved: Story = { args: { failed: true } };

/** The answer in the account settings. */
export const Setting: Story = {
  render: () => {
    const Line = () => {
      const [allowed, setAllowed] = useState(false);
      return (
        <div className="max-w-4xl p-6">
          <Card className="px-4 py-1">
            <UsageDataSetting allowed={allowed} onChange={setAllowed} />
          </Card>
        </div>
      );
    };
    return <Line />;
  },
};
