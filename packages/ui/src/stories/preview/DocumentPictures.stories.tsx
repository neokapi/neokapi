import type { Meta, StoryObj } from "@storybook/react-vite";
import DocumentViewer from "../../components/preview/DocumentViewer";
import FormatPreview from "../../components/preview/FormatPreview";
import { ofTheWeb, withMedia } from "./pictures";

const meta: Meta = {
  title: "Preview/Pictures in a document",
  parameters: {
    docs: {
      description: {
        component:
          "A preview requests nothing a document names. A picture on the web shows its text, and one that holds its own bytes is drawn.",
      },
    },
  },
};

export default meta;
type Story = StoryObj;

/** One picture on the web, and one that holds its own bytes. */
export const OnTheWebAndItsOwn: Story = {
  render: () => <FormatPreview tree={ofTheWeb} className="max-w-xl p-4" />,
};

/** The host answers for the address, and the picture is drawn. */
export const ResolvedByTheHost: Story = {
  render: () => (
    <FormatPreview
      tree={ofTheWeb}
      className="max-w-xl p-4"
      resolveImage={() =>
        `data:image/svg+xml,${encodeURIComponent(
          '<svg xmlns="http://www.w3.org/2000/svg" width="120" height="48"><rect width="120" height="48" fill="#b45309"/></svg>',
        )}`
      }
    />
  ),
};

/** A picture file whose own address is on the web. */
export const PictureFileOnTheWeb: Story = {
  render: () => (
    <DocumentViewer
      filename="harbour"
      tree={withMedia("image/png")}
      defaultTab="media"
      className="max-w-xl"
    />
  ),
};

/** A film whose own address is on the web. */
export const FilmOnTheWeb: Story = {
  render: () => (
    <DocumentViewer
      filename="harbour"
      tree={withMedia("video/mp4")}
      defaultTab="media"
      className="max-w-xl"
    />
  ),
};
