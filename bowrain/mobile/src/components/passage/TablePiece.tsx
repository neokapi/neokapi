// Some rows of a table. A long table is drawn in pieces, one to a row of the
// list, and they scroll sideways together. The first column stays in view while
// the others move, where it leaves room for them.
import { drawLook } from "@neokapi/kapi-format";
import { useEffect, useMemo, useRef, type ComponentRef } from "react";
import { Animated, ScrollView, useColorScheme, useWindowDimensions, View } from "react-native";

import type { Cell, TablePiece as Piece } from "../../lib/passageRows";
import { useColumnWidth } from "../Pane";
import { DocumentText, type OpenMarks } from "./UnitText";

/** The space beside a table, the size of its text, and what a cell's own edges take. */
const MARGIN = 16;
const EM = 14;
const PADDING = 20;
const NARROWEST = 48;
/** Beside a translation the place has its original and its state, which need some room. */
const NARROWEST_AT_PLACE = 170;
const WIDEST = 220;
/** The most of the screen the column that stays may take. */
const STAYS_WITHIN = 0.45;

type Scroller = ComponentRef<typeof ScrollView>;

/** What the pieces of one table have in common while the document is open. */
export interface TableFrame {
  widths: number[];
  /** How far the table is scrolled, and the pieces that follow. */
  x: number;
  leader: Scroller | null;
  pieces: Set<Scroller>;
}

/**
 * How wide each column is: its longest line where that is short, and never less
 * than its longest word up to a limit. The columns of a small table fill the
 * screen.
 */
export function columnWidths(
  columns: Piece["columns"],
  room: number,
  scale: number,
  focus?: number,
): number[] {
  const widths = columns.map(({ line, word }, i) => {
    const at = (ems: number) => ems * EM * scale + PADDING;
    return Math.round(
      Math.max(
        i === focus ? NARROWEST_AT_PLACE : NARROWEST,
        Math.min(at(line), Math.max(at(word), WIDEST), 2 * WIDEST),
      ),
    );
  });
  const total = widths.reduce((a, b) => a + b, 0);
  return total >= room ? widths : widths.map((w) => (w * room) / total);
}

const span = (widths: readonly number[], from: number, to: number) =>
  widths.slice(from, to).reduce((a, b) => a + b, 0);

/** The width of the column that stays, or 0 where none does. */
function staying(piece: Piece, widths: readonly number[], room: number): number {
  const fits = widths.length > 1 && widths[0] <= room * STAYS_WITHIN;
  return fits && !piece.rtl ? widths[0] : 0;
}

/** Where a table is scrolled to when it opens, so that the text in focus is in view. */
export function openAt(piece: Piece, widths: readonly number[], room: number): number {
  const total = span(widths, 0, widths.length);
  const most = Math.max(0, total - room);
  if (piece.focus === undefined) return piece.rtl ? most : 0;
  const cell = piece.rows[0].cells.find((c) => c.from === piece.focus);
  const before = span(widths, 0, piece.focus);
  const width = span(widths, piece.focus, cell?.to ?? piece.focus + 1);
  const left = piece.rtl ? total - before - width : before;
  const stays = staying(piece, widths, room);
  if (left + width <= room) return 0;
  return Math.min(most, Math.max(0, left - stays - Math.max(0, (room - stays - width) / 2)));
}

export function useTableFrames(translated: boolean) {
  const { fontScale } = useWindowDimensions();
  const width = useColumnWidth();
  const room = width - 2 * MARGIN;
  const frames = useRef(new Map<string, TableFrame>());
  // The widths belong to one size of screen and of text.
  const size = useRef("");
  const now = `${room}/${fontScale}`;
  if (size.current !== now) {
    size.current = now;
    frames.current.clear();
  }
  return (pieces: readonly Piece[]): Map<string, TableFrame> => {
    for (const piece of pieces) {
      const known = frames.current.get(piece.table);
      // Reading on does not move the columns, unless there are more of them.
      if (known?.widths.length === piece.columns.length) continue;
      const opened = pieces.find((p) => p.table === piece.table && p.focus !== undefined) ?? piece;
      const widths = columnWidths(
        piece.columns,
        room,
        fontScale,
        translated ? opened.focus : undefined,
      );
      frames.current.set(piece.table, {
        widths,
        x: known?.x ?? openAt(opened, widths, room),
        leader: null,
        pieces: known?.pieces ?? new Set(),
      });
    }
    return frames.current;
  };
}

export function TablePiece({
  piece,
  frame,
  asked,
  onOpenMarks,
}: {
  piece: Piece;
  frame: TableFrame;
  asked: string | undefined;
  onOpenMarks: OpenMarks;
}) {
  const width = useColumnWidth();
  const room = width - 2 * MARGIN;
  const { widths } = frame;
  const stays = staying(piece, widths, room);
  const start = useRef(frame.x).current;
  const x = useRef(new Animated.Value(start)).current;
  const scroller = useRef<Scroller>(null);

  useEffect(() => {
    const own = scroller.current;
    if (!own) return;
    frame.pieces.add(own);
    if (frame.x !== start) own.scrollTo({ x: frame.x, animated: false });
    return () => void frame.pieces.delete(own);
  }, [frame, start]);

  const lead = () => {
    frame.leader = scroller.current;
  };
  const onScroll = useMemo(
    () =>
      Animated.event([{ nativeEvent: { contentOffset: { x } } }], {
        useNativeDriver: true,
        listener: (e: { nativeEvent: { contentOffset: { x: number } } }) => {
          // The pieces that follow report their own moves too.
          if (frame.leader !== scroller.current) return;
          frame.x = e.nativeEvent.contentOffset.x;
          for (const other of frame.pieces) {
            if (other !== scroller.current) other.scrollTo({ x: frame.x, animated: false });
          }
        },
      }),
    [frame, x],
  );

  return (
    <View className={`mx-4 ${piece.opens ? "mt-2" : ""} ${piece.ends ? "mb-2" : ""}`}>
      <Animated.ScrollView
        ref={scroller}
        testID="explore-document-table"
        horizontal
        bounces={false}
        nestedScrollEnabled
        showsHorizontalScrollIndicator={piece.ends}
        contentOffset={{ x: start, y: 0 }}
        scrollEventThrottle={16}
        onScrollBeginDrag={lead}
        onScroll={onScroll}
      >
        <View>
          {piece.rows.map(({ row, heads, cells }, i) => (
            <View key={row} className={piece.rtl ? "flex-row-reverse" : "flex-row"}>
              {cells.map((cell) => {
                const drawn = (
                  <TableCell
                    cell={cell}
                    width={span(widths, cell.from, cell.to)}
                    heads={heads}
                    first={{ row: piece.opens && i === 0, column: cell.from === 0 }}
                    rtl={piece.rtl}
                    asked={asked}
                    onOpenMarks={onOpenMarks}
                  />
                );
                return stays > 0 && cell.from === 0 && cell.to === 1 ? (
                  <Animated.View
                    key={cell.from}
                    testID="explore-document-stays"
                    className="bg-background"
                    style={{ zIndex: 1, transform: [{ translateX: x }] }}
                  >
                    {drawn}
                  </Animated.View>
                ) : (
                  <View key={cell.from}>{drawn}</View>
                );
              })}
            </View>
          ))}
        </View>
      </Animated.ScrollView>
    </View>
  );
}

function TableCell({
  cell,
  width,
  heads,
  first,
  rtl,
  asked,
  onOpenMarks,
}: {
  cell: Cell;
  width: number;
  /** The row holds headings alone. */
  heads: boolean;
  first: { row: boolean; column: boolean };
  rtl: boolean;
  asked: string | undefined;
  onOpenMarks: OpenMarks;
}) {
  const theme = useColorScheme() === "dark" ? "dark" : "light";
  const focus = cell.texts.some((t) => t.unit.focus);
  const ground = focus ? undefined : drawLook({ background: cell.background }).background?.[theme];
  const edges = [
    first.row ? "border-t" : "",
    cell.goesOn ? "" : "border-b",
    rtl ? "border-l" : "border-r",
    first.column ? (rtl ? "border-r" : "border-l") : "",
  ].join(" ");
  return (
    <View
      testID={focus ? "explore-document-focus" : "explore-document-cell"}
      accessibilityState={focus ? { selected: true } : undefined}
      className={`border-border grow gap-1 px-2 py-1.5 ${edges} ${
        cell.header || heads ? "bg-muted" : ""
      }`}
      style={{ width, ...(ground ? { backgroundColor: ground } : {}) }}
    >
      {cell.texts.map((text) => (
        <DocumentText
          key={text.unit.id}
          text={text}
          asked={asked}
          small
          onOpenMarks={onOpenMarks}
        />
      ))}
      {focus ? (
        <View
          pointerEvents="none"
          className="border-primary absolute inset-0 rounded-sm border-2"
        />
      ) : null}
    </View>
  );
}
