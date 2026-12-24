// A place in its document, drawn from the passage contract
// (`kapi.passage/v1` in @neokapi/contract-types).

export { PassageView } from "./PassageView";
export type { DrawnRung, PassageReading, PassageViewProps } from "./PassageView";
export { PassageAt, PassageRefused } from "./PassageAt";
export type { PassageAtProps, PassageRead } from "./PassageAt";
export { PassagePlaces } from "./PassagePlaces";
export type { PassagePlacesProps } from "./PassagePlaces";
export { DocumentView } from "./DocumentView";
export type { DocumentViewProps } from "./DocumentView";
export { growPassage } from "./grow";
export type { PassageSide } from "./grow";
export { addTableHeads, tablesWithoutHeads } from "./tables";
