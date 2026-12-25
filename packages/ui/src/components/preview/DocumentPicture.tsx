import type { PassagePicture } from "@neokapi/contract-types";
import { t } from "@neokapi/i18n-react/runtime";
import { Image as ImageIcon } from "lucide-react";
import * as React from "react";
import { cn } from "../../lib/utils";
import { ownBytes } from "./ownBytes";
import styles from "./FormatPreview.module.css";

/** Why a picture of a document is not shown. */
export type PictureWithheld = "kind" | "size" | "failed";

/** A picture that was asked for: where the page has it, or why it is not shown. */
export type LoadedPicture = { url: string } | { withheld: PictureWithheld };

/**
 * Reads a picture out of a document, by the id a passage gives it. The address in
 * the answer holds the picture itself (`data:`, `blob:`), and any other is not
 * followed.
 */
export type LoadPicture = (doc: string, id: string) => Promise<LoadedPicture>;

/**
 * How the app around a document reads its pictures. It stays the same function
 * from one render to the next, and a new one reads them again. Without it, each
 * picture has its frame.
 */
export const LoadPictureContext = React.createContext<LoadPicture | undefined>(undefined);

/** Why a picture is not shown, by the code of the change contract that refuses it. */
export function whyWithheld(code: string | undefined): PictureWithheld {
  if (code === "unsupported") return "kind";
  return code === "budget_exceeded" ? "size" : "failed";
}

/** The document whose pictures are drawn. */
export const PictureDocContext = React.createContext<string | undefined>(undefined);

/** How far from the edge of the screen a picture is asked for. */
const NEAR = "600px 0px";

/** Whether an element has come near the screen once. */
function useNear(at: React.RefObject<Element | null>): boolean {
  const [near, setNear] = React.useState(typeof IntersectionObserver === "undefined");
  React.useEffect(() => {
    if (near || !at.current) return;
    const seen = new IntersectionObserver(
      (entries) => entries.some((e) => e.isIntersecting) && setNear(true),
      { rootMargin: NEAR },
    );
    seen.observe(at.current);
    return () => seen.disconnect();
  }, [near, at]);
  return near;
}

/** The picture, once it is near the screen and read. */
function useLoaded(id: string | undefined, near: boolean): LoadedPicture | undefined {
  const load = React.useContext(LoadPictureContext);
  const doc = React.useContext(PictureDocContext);
  // Two documents can name a picture alike: an Office file numbers its own.
  const [loaded, setLoaded] = React.useState<{ doc: string; id: string; is: LoadedPicture }>();
  React.useEffect(() => {
    if (!id || !near || !load || doc === undefined) return;
    let current = true;
    const show = (is: LoadedPicture) => current && setLoaded({ doc, id, is });
    load(doc, id).then(show, () => show({ withheld: "failed" }));
    return () => void (current = false);
  }, [id, near, load, doc]);
  return loaded?.id === id && loaded?.doc === doc ? loaded?.is : undefined;
}

/** A frame lower or narrower than this, in pixels, has no room for words. */
const ROOM = { width: 96, height: 48 };

const percent = (share: number) => `${share * 100}%`;

/** Where the whole picture lies behind the part of it that the document shows. */
function croppedTo({
  left = 0,
  top = 0,
  right = 0,
  bottom = 0,
}: NonNullable<PassagePicture["crop"]>) {
  const across = 1 - left - right;
  const down = 1 - top - bottom;
  if (!(across > 0 && down > 0)) return undefined;
  return {
    position: "absolute",
    left: percent(-left / across),
    top: percent(-top / down),
    width: percent(1 / across),
    height: percent(1 / down),
  } as const;
}

/** What stands in the frame of a picture that is not here. */
function whyNot(picture: PassagePicture, loaded: LoadedPicture | undefined): string | undefined {
  if (picture.linked) return t("Linked, not part of the file");
  if (!loaded || "url" in loaded) return undefined;
  switch (loaded.withheld) {
    case "kind":
      return t("This kind of picture is not shown here");
    case "size":
      return t("Too large to show here");
    case "failed":
      return t("The picture could not be read");
  }
}

/**
 * A picture of a document, at the size the document shows it, or a frame of that
 * size with what it shows in words. A document chooses what is in it, so only a
 * picture that its holder gave is drawn, and as a picture: nothing in it runs.
 */
export function DocumentPicture({
  picture,
  className,
}: {
  picture: PassagePicture;
  className?: string;
}): React.ReactElement {
  const at = React.useRef<HTMLSpanElement>(null);
  const near = useNear(at);
  const loaded = useLoaded(picture.id, near);
  const url = loaded && "url" in loaded ? ownBytes(loaded.url) : undefined;
  const [broken, setBroken] = React.useState<string>();
  const answer: LoadedPicture | undefined =
    loaded && "url" in loaded && (!url || broken === url) ? { withheld: "failed" } : loaded;
  const shown = url !== undefined && broken !== url;
  const { width = 0, height = 0, crop } = picture;
  const sized = width > 0 && height > 0;
  const label = t("Picture", "a picture of a document");
  // The words of a captioned picture stand beside it.
  const words = picture.captioned ? undefined : picture.text;
  const why = whyNot(picture, answer);
  const room = !sized || (width >= ROOM.width && height >= ROOM.height);
  const box = sized
    ? ({
        "--picture-width": `${width}px`,
        "--picture-ratio": width / height,
      } as React.CSSProperties)
    : undefined;
  return (
    <span
      ref={at}
      className={cn(styles.picture, !shown && !room && styles.pictureChip, className)}
      style={box}
      data-document-picture={shown ? "shown" : why ? "withheld" : "frame"}
      data-sized={sized || undefined}
      {...(!shown && !room && why ? { title: why } : {})}
    >
      {shown ? (
        <img
          src={url}
          alt={words ?? label}
          draggable={false}
          decoding="async"
          onError={() => setBroken(url)}
          {...(sized && crop ? { style: croppedTo(crop) } : {})}
        />
      ) : (
        <span className={styles.pictureFrame}>
          <ImageIcon aria-hidden />
          <span className={styles.pictureWords} dir="auto">
            {words ?? label}
          </span>
          {why && room && <span className={styles.pictureWhy}>{why}</span>}
        </span>
      )}
    </span>
  );
}

/** A picture with a line of its own, among the texts of its document. */
export function PictureLine({ picture }: { picture: PassagePicture }): React.ReactElement {
  return (
    <figure className={styles.figure}>
      {picture.slide !== undefined && (
        <figcaption>{t("Slide {number}, which has no text", { number: picture.slide })}</figcaption>
      )}
      <DocumentPicture picture={picture} />
    </figure>
  );
}
