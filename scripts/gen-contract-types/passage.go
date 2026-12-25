package main

// passage.go emits packages/contract-types/src/passage.gen.ts: a place in its
// document (kapi.passage/v1), as a checkout and a server answer it. The structs
// are reflected with the doc comments of their Go declarations, so the shared
// document view draws exactly what core/passage marshals.

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// passageTypes are the structs a passage marshals, in the order they are
// declared.
var passageTypes = []emitType{
	{"PassageRequest", reflect.TypeFor[passage.Request](), ""},
	{"PassageOnly", reflect.TypeFor[passage.Only](), ""},
	{"PassageCounts", reflect.TypeFor[passage.Counts](), ""},
	{"Passage", reflect.TypeFor[passage.Passage](), ""},
	{"PassageDocument", reflect.TypeFor[passage.Document](), ""},
	{"PassageOwner", reflect.TypeFor[passage.Owner](), ""},
	{"PassageContainer", reflect.TypeFor[passage.Container](), ""},
	{"PassageCell", reflect.TypeFor[passage.Cell](), ""},
	{"PassageTableSize", reflect.TypeFor[passage.TableSize](), ""},
	{"PassageAppearance", reflect.TypeFor[passage.Appearance](), ""},
	{"PassagePicture", reflect.TypeFor[passage.Picture](), ""},
	{"PassageUnit", reflect.TypeFor[passage.Unit](), ""},
	{"PassageText", reflect.TypeFor[passage.Text](), ""},
	{"PassageAccess", reflect.TypeFor[passage.Access](), ""},
	{"PassageLive", reflect.TypeFor[passage.Live](), ""},
	{"PassageStep", reflect.TypeFor[passage.Step](), ""},
	{"PassageWords", reflect.TypeFor[passage.Words](), ""},
	{"PassageMark", reflect.TypeFor[passage.Mark](), ""},
	{"PassageUnread", reflect.TypeFor[passage.Unread](), ""},
}

// passageUnions are the string types a passage names.
var passageUnions = []changeUnion{
	{"PassageExtent", reflect.TypeFor[passage.Extent](), "PASSAGE_EXTENTS"},
	{"PassageStanding", reflect.TypeFor[passage.Standing](), "PASSAGE_STANDINGS"},
	{"PassageOwnerKind", reflect.TypeFor[passage.OwnerKind](), "PASSAGE_OWNER_KINDS"},
	{"PassageContainerKind", reflect.TypeFor[passage.ContainerKind](), "PASSAGE_CONTAINER_KINDS"},
	{"PassageRole", reflect.TypeFor[passage.Role](), "PASSAGE_ROLES"},
	{"PassageAccessState", reflect.TypeFor[passage.AccessState](), "PASSAGE_ACCESS_STATES"},
	{"PassageRung", reflect.TypeFor[passage.Rung](), "PASSAGE_RUNGS"},
	{"PassageWhy", reflect.TypeFor[passage.Why](), "PASSAGE_WHYS"},
	{"PassageMarkKind", reflect.TypeFor[passage.MarkKind](), "PASSAGE_MARK_KINDS"},
	{"PassageTermState", reflect.TypeFor[passage.TermState](), "PASSAGE_TERM_STATES"},
	{"PassageUnreadWhy", reflect.TypeFor[passage.UnreadWhy](), "PASSAGE_UNREAD_WHYS"},
}

// passageContentTypes are the types of the content model a passage names, which
// content.gen.ts declares.
var passageContentTypes = map[reflect.Type]string{
	reflect.TypeFor[model.Run]():          "Run",
	reflect.TypeFor[model.Anchor]():       "Anchor",
	reflect.TypeFor[model.Align]():        "Align",
	reflect.TypeFor[model.TextSize]():     "TextSize",
	reflect.TypeFor[model.Color]():        "Color",
	reflect.TypeFor[model.TextLook]():     "TextLook",
	reflect.TypeFor[model.BlankFill]():    "BlankFill",
	reflect.TypeFor[model.PicturePlace](): "PicturePlace",
	reflect.TypeFor[model.Crop]():         "Crop",
}

// passageFieldTypes overrides the reflected type of a field where the Go type
// says less than the contract does.
var passageFieldTypes = map[fieldKey]string{
	// Passage.Schema is always passage.Schema.
	{reflect.TypeFor[passage.Passage](), "Schema"}: "typeof PASSAGE_SCHEMA_ID",
	// A unit's references always name a block, so they are what an operation's
	// at takes.
	{reflect.TypeFor[passage.Unit](), "Ref"}:     "ChangeRef",
	{reflect.TypeFor[passage.Unit](), "Repeats"}: "ChangeRef",
	// A fix is the one kind of operation check.Fix writes.
	{reflect.TypeFor[passage.Mark](), "Fix"}: "ReplaceTextOp",
}

// emitPassage renders passage.gen.ts as a string.
func emitPassage() (string, error) {
	docs, err := parseGoDocs("core/passage")
	if err != nil {
		return "", err
	}
	g := &goTS{
		docs:   docs,
		names:  map[reflect.Type]string{reflect.TypeFor[passage.Address](): "PassageAddress"},
		fields: passageFieldTypes, used: map[fieldKey]bool{},
		external: map[string]bool{}, imported: map[string]bool{},
	}
	for t, name := range passageContentTypes {
		g.names[t], g.external[name] = name, true
	}
	for _, u := range passageUnions {
		g.names[u.typ] = u.name
	}
	for _, e := range passageTypes {
		g.names[e.typ] = e.name
	}

	var body strings.Builder
	address, err := emitPassageAddress(docs)
	if err != nil {
		return "", err
	}
	body.WriteString("\n" + address)
	for _, u := range passageUnions {
		union, err := renderConstUnion(docs, u)
		if err != nil {
			return "", err
		}
		body.WriteString(union)
	}
	for _, e := range passageTypes {
		decl, err := g.declare(e)
		if err != nil {
			return "", fmt.Errorf("render %s: %w", e.name, err)
		}
		body.WriteString("\n" + decl)
	}
	if err := g.unusedFields(); err != nil {
		return "", err
	}
	content := slices.Sorted(maps.Values(passageContentTypes))
	for _, name := range content {
		if !g.imported[name] {
			return "", fmt.Errorf("a passage no longer names %s; drop the import", name)
		}
	}

	var b strings.Builder
	b.WriteString("// GENERATED by scripts/gen-contract-types. DO NOT EDIT.\n")
	b.WriteString("// Regenerate with `make generate-contract-types`; the drift gate is\n")
	b.WriteString("// `make check-contract-types` (mirrors check-reference-docs).\n")
	b.WriteString("//\n")
	b.WriteString("// The passages AD: a place in its document, with everything recorded about\n")
	b.WriteString("// it. Reflected from the core/passage structs a checkout and a server\n")
	b.WriteString("// marshal, with the doc comments of their Go declarations.\n\n")
	b.WriteString("import type { ChangeRef, ReplaceTextOp } from \"./change.gen.ts\";\n")
	b.WriteString("import type {\n  " + strings.Join(content, ",\n  ") + ",\n} from \"./content.gen.ts\";\n\n")
	b.WriteString("/** The tag every passage carries. Mirrors core/passage.Schema. */\n")
	fmt.Fprintf(&b, "export const PASSAGE_SCHEMA_ID = %s;\n\n", jsonString(passage.Schema))
	b.WriteString("/** The most units one page of a document holds, and how many when none is asked for. */\n")
	fmt.Fprintf(&b, "export const PASSAGE_LIMITS = { default: %d, max: %d } as const;\n", passage.DefaultLimit, passage.MaxLimit)
	b.WriteString(body.String())
	return b.String(), nil
}

// emitPassageAddress renders the JSON passage.Address writes. An address
// marshals itself, so its keys are read from what it writes: the document
// always, and the rest where it names them.
func emitPassageAddress(docs *goDocs) (string, error) {
	fr, err := model.ParseEditionKey("fr")
	if err != nil {
		return "", err
	}
	full, err := json.Marshal(passage.Address{
		Doc: "d", Block: "b", Edition: fr, Words: "w", Occurrence: 1,
	})
	if err != nil {
		return "", err
	}
	bare, err := json.Marshal(passage.Address{Doc: "d"})
	if err != nil {
		return "", err
	}
	f, err := decodeOrdered(full)
	if err != nil {
		return "", err
	}
	e, err := decodeOrdered(bare)
	if err != nil {
		return "", err
	}
	t := reflect.TypeFor[passage.Address]()
	var b strings.Builder
	b.WriteString(jsDoc(docs.typeDoc(t)+"\n\nMirrors the JSON "+goPath(t)+" writes.", ""))
	b.WriteString("export interface PassageAddress {\n")
	for _, k := range f.keys {
		ts := "string"
		if _, ok := f.obj[k].val.(string); !ok {
			ts = "number"
		}
		q := ""
		if !e.has(k) {
			q = "?"
		}
		fmt.Fprintf(&b, "  %s%s: %s;\n", tsKey(k), q, ts)
	}
	b.WriteString("}\n")
	return b.String(), nil
}
