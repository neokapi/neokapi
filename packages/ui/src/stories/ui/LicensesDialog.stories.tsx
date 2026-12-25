import type { Meta, StoryObj } from "@storybook/react-vite";
import { LicensesDialog } from "../../components/composites/licenses-dialog";

/** Answers the dialog's two requests in place of the files of a desktop build. */
function answerWith(files: Record<string, string>) {
  const real = window.fetch;
  window.fetch = (input, init) => {
    const path = String(input);
    if (!path.startsWith("/licenses/")) return real(input, init);
    const text = files[path];
    return Promise.resolve(new Response(text ?? "", { status: text ? 200 : 404 }));
  };
  return () => {
    window.fetch = real;
  };
}

const meta = {
  title: "Foundations/LicensesDialog",
  component: LicensesDialog,
  args: { open: true, onOpenChange: () => {} },
} satisfies Meta<typeof LicensesDialog>;
export default meta;
type Story = StoryObj<typeof meta>;

export const Texts: Story = {
  beforeEach: () =>
    answerWith({
      "/licenses/libraries.txt": "Kapi\n\n  Apache License\n  Version 2.0, January 2004",
      "/licenses/packages.md": "## react\n\nMIT License",
    }),
};

export const BuildWithoutTheTexts: Story = { beforeEach: () => answerWith({}) };
