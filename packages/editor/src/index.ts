// @neokapi/editor: the editing layer Kapi Desktop and the Bowrain web app
// both draw (Apache-2.0). It sits above the preview kit in
// @neokapi/ui-primitives and holds the editor's model types, the block views,
// the edition editor and the change loop that sends a change set and handles
// its refusals. A host supplies the data through a port; nothing here reads a
// backend of its own. The modules arrive from the two apps one step at a time.

export {};
