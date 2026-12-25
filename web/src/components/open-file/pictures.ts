import { whyWithheld, type LoadedPicture, type LoadPicture } from "@neokapi/ui-primitives/preview";
import type { PictureResult } from "@neokapi/kapi-playground/runtime";

// The pictures of the opened file. The engine reads each one out of the file, in the
// browser, when the reader comes near it, and the page keeps it until the file is
// closed. Nothing is loaded from anywhere else.

/** Reads one picture of the file, by its id. */
type ReadPicture = (id: string) => Promise<PictureResult>;

export interface FilePictures {
  load: LoadPicture;
  /** Lets go of every picture. */
  close: () => void;
}

/**
 * Loads the pictures of one file. `withFile` gives the engine the file for the
 * length of its argument. The pictures asked for until then are all read at
 * once, so a page with many does not hand the file over for each.
 */
export function filePictures(
  withFile: (use: (read: ReadPicture) => Promise<void>) => Promise<void>,
): FilePictures {
  let kept = new Map<string, Promise<LoadedPicture>>();
  let urls: string[] = [];
  let waiting: { id: string; done: (is: LoadedPicture) => void }[] = [];
  let reading = false;
  // Goes up when the page lets go, so a picture read by then is not kept.
  let round = 0;

  const show = (read: PictureResult): LoadedPicture => {
    if (!read.ok) return { withheld: whyWithheld(read.code) };
    const url = URL.createObjectURL(new Blob([read.data as BlobPart], { type: read.type }));
    urls.push(url);
    return { url };
  };

  const readWaiting = async () => {
    reading = true;
    try {
      await withFile(async (read) => {
        for (let next = waiting.shift(); next; next = waiting.shift()) {
          const { id, done } = next;
          const asked = round;
          const is = await read(id).catch((): PictureResult => ({ ok: false, error: "" }));
          done(asked === round ? show(is) : { withheld: "failed" });
        }
      });
    } catch {
      for (const { done } of waiting) done({ withheld: "failed" });
      waiting = [];
    } finally {
      reading = false;
    }
    if (waiting.length > 0) void readWaiting();
  };

  return {
    load(_doc, id) {
      let picture = kept.get(id);
      if (!picture) {
        picture = new Promise((done) => waiting.push({ id, done }));
        kept.set(id, picture);
        if (!reading) void readWaiting();
      }
      return picture;
    },
    close() {
      round += 1;
      for (const url of urls) URL.revokeObjectURL(url);
      urls = [];
      kept = new Map();
      for (const { done } of waiting) done({ withheld: "failed" });
      waiting = [];
    },
  };
}
