import type { Meta, StoryObj } from "@storybook/react-vite";
import type { ApiAdapter } from "../../api/adapter";
import { DownloadTranslation } from "../../components/document/DownloadTranslation";
import { ApiError } from "../../errors/ApiError";
import { createProvidersDecorator } from "../decorators";
import { sampleProject } from "../fixtures";

const about = {
  texts: 11,
  translated: 8,
  waiting: 3,
  writable: true,
  file_name: "proposal.nb.docx",
};

/**
 * An uploaded document in another language, as a file. The server keeps the
 * texts and not the file, so the person chooses the original again.
 */
const meta: Meta<typeof DownloadTranslation> = {
  title: "Document/Download translation",
  component: DownloadTranslation,
  args: {
    project: { ...sampleProject, editable: true, collections: [] },
    stream: "main",
    item: "proposal.docx",
    locale: "nb",
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Download translation" }));
  },
};

export default meta;
type Story = StoryObj<typeof DownloadTranslation>;

const on = (over: Partial<ApiAdapter>) => ({
  decorators: [createProvidersDecorator(undefined, over)],
});

/** Some texts are approved, and the others wait for a reviewer. */
export const Ready: Story = on({ getFileTranslation: async () => about });

export const NothingReady: Story = on({
  getFileTranslation: async () => ({ ...about, translated: 0, waiting: 11 }),
});

export const OnlyRead: Story = on({
  getFileTranslation: async () => ({ ...about, writable: false }),
});

const choose = async ({ canvas, userEvent }: Parameters<NonNullable<Story["play"]>>[0]) => {
  await userEvent.click(await canvas.findByRole("button", { name: "Download translation" }));
  const input = await new Promise<HTMLInputElement>((found) => {
    const look = () => {
      const at = document.querySelector<HTMLInputElement>('[data-slot="original-file"]');
      if (at) found(at);
      else setTimeout(look, 20);
    };
    look();
  });
  await userEvent.upload(input, new File(["…"], "proposal.docx"));
};

/** The chosen file is a newer version of the document. */
export const AnotherVersion: Story = {
  play: choose,
  ...on({
    getFileTranslation: async () => about,
    translateFile: async () => {
      throw new ApiError({
        message: "",
        status: 409,
        code: "file_differs",
        details: { matched: 10, in_file: 12, in_document: 11 },
        bodyText: "",
      });
    },
  }),
};

export const NotReadable: Story = {
  play: choose,
  ...on({
    getFileTranslation: async () => about,
    translateFile: async () => {
      throw new ApiError({ message: "", status: 422, code: "file_unreadable", bodyText: "" });
    },
  }),
};
