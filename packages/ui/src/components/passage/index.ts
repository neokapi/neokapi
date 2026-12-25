// A place in its document, drawn from the passage contract
// (`kapi.passage/v1` in @neokapi/contract-types).

export { PassageView } from "./PassageView";
export type {
  CanGoOn,
  DrawnRung,
  FitsText,
  PassageReading,
  PassageViewProps,
  PlaceParts,
  PlaceText,
} from "./PassageView";
export { PassageAt, PassageRefused } from "./PassageAt";
export type { PassageAtProps, PassageRead } from "./PassageAt";
export { PassagePlaces } from "./PassagePlaces";
export type { PassagePlacesProps } from "./PassagePlaces";
export { DocumentView } from "./DocumentView";
export type { DocumentPanel, DocumentViewProps } from "./DocumentView";
export { editionName } from "./words";
export { FixSaid } from "./Fixes";
export type { FixOutcome, PassageFixes } from "./Fixes";
export { growPassage } from "./grow";
export type { PassageSide } from "./grow";
export { LoadPictureContext, whyWithheld } from "../preview/DocumentPicture";
export type { LoadedPicture, LoadPicture } from "../preview/DocumentPicture";
export { addTableHeads, tablesWithoutHeads } from "./tables";
export { StandingToggles } from "./Narrow";
export type { StandingTogglesProps } from "./Narrow";
