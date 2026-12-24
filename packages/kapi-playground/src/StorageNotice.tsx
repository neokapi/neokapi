import React from "react";
import { describeStorage } from "@neokapi/engine/storage";
import type { StorageInfo } from "@neokapi/engine/storage";

export interface StorageNoticeProps {
  /** Where the engine keeps its workspace, once it has started. */
  storage?: StorageInfo;
  className?: string;
}

/**
 * Says that the workspace a reader may have here did not open this time.
 * Nothing in the other cases: the files panel says where the files are.
 */
export default function StorageNotice({
  storage,
  className,
}: StorageNoticeProps): React.ReactElement | null {
  if (storage?.reason !== "failed") return null;
  return (
    <p role="status" className={className}>
      {describeStorage(storage)}
    </p>
  );
}
