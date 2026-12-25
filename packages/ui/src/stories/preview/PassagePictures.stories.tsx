import type { Meta, StoryObj } from "@storybook/react-vite";
import { LoadPictureContext, PassageView } from "../../components/passage";
import {
  guideTranslated,
  guideWithPictures,
  loadFromFile,
  neverLoads,
  picturesNotShown,
  sheetWithPictures,
  slidesWithPictures,
} from "./officePictures";

const meta = {
  title: "Preview/Passage pictures",
  component: PassageView,
  parameters: {
    docs: {
      description: {
        component:
          "The pictures of a document, where the document has them and in the size it shows them. The app around the view reads them. A picture that isn't here has a frame of its size, with its words and the reason.",
      },
    },
  },
  decorators: [
    (Story) => (
      <LoadPictureContext.Provider value={loadFromFile}>
        <div className="mx-auto max-w-3xl p-6 max-sm:p-3">
          <Story />
        </div>
      </LoadPictureContext.Provider>
    ),
  ],
  args: { passage: guideWithPictures },
} satisfies Meta<typeof PassageView>;

export default meta;
type Story = StoryObj<typeof meta>;

const onAPhone: Story["decorators"] = [
  (Story) => (
    <div className="mx-auto w-[390px] border-x border-border">
      <Story />
    </div>
  ),
];

/** A small picture in the sentence, one with a caption, and a drawing with nothing behind it. */
export const InADocument: Story = {};

/** The picture stands in the translation. The English under it has a code there. */
export const InATranslation: Story = { args: { passage: guideTranslated } };

/** A cropped picture, and a slide that has a picture and no text. */
export const OnSlides: Story = { args: { passage: slidesWithPictures } };

/** A picture in a cell of its own. */
export const InASheet: Story = { args: { passage: sheetWithPictures } };

/** A linked picture, a kind that isn't drawn, one that is too large, and one that can't be read. */
export const NotShown: Story = { args: { passage: picturesNotShown } };

/** Until a picture is read, its frame holds its place. */
export const BeforeTheyAreRead: Story = {
  decorators: [
    (Story) => (
      <LoadPictureContext.Provider value={neverLoads}>
        <Story />
      </LoadPictureContext.Provider>
    ),
  ],
};

/** An app that can't read the file, such as the web app, draws the frames. */
export const WithoutTheFile: Story = {
  decorators: [
    (Story) => (
      <LoadPictureContext.Provider value={undefined}>
        <Story />
      </LoadPictureContext.Provider>
    ),
  ],
};

export const PhoneWidthPictures: Story = { decorators: onAPhone };
export const PhoneWidthSheetPictures: Story = {
  args: { passage: sheetWithPictures },
  decorators: onAPhone,
};
