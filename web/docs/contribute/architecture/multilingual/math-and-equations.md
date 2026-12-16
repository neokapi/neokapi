---
id: math-and-equations
sidebar_position: 4
title: "Math and equations"
description: "The reader captures the original equation markup and writes it back byte for byte. A cgo-free converter renders it as portable MathML and LaTeX on parity-safe carriers. A sub-skeleton makes the prose inside an equation translatable and splices the translation back in place."
keywords: [neokapi, architecture decision, math, equations, OMML, MathML, LaTeX, formula, sub-skeleton, byte-exact]
---

# Math and equations

## Summary {#summary}

An equation in a document is content. An ingestion pipeline reads a display
equation as context. An equation can also contain natural-language prose,
such as a "where", an "otherwise" or a spelled-out unit, and that prose needs
translation. neokapi handles math as first-class content and never corrupts
the original source markup.

The design separates these concerns:

- The **original markup stays verbatim.** The reader captures OMML (Office
  Math Markup Language, ECMA-376 Part 1 §22.1) byte for byte, and the writer
  replays it byte for byte. The round trip never serializes a parsed model
  back into the document.
- A **cgo-free converter** parses OMML into a small portable AST and renders
  Presentation MathML and LaTeX. This *projection* only produces extra
  portable renderings. It is never used to rebuild the source.
- Those renderings are stored on **parity-safe placeholder carriers**. A
  cross-format writer can emit math in each target's own notation, and
  head-to-head parity output stays byte-identical.
- **Standalone equations appear as non-translatable formula blocks.**
  Ingestion receives the whole formula, and a cross-format export can render
  it.
- A skeleton **sub-skeleton** makes the **prose inside an equation**
  translatable. It splices the translation into the original OMML in place
  and leaves every other byte untouched.

## Reasons for the layers {#why-it-is-layered-this-way}

Three properties of math shape the design.

**Math is context.** A formula has meaning that downstream ingestion can use.
The reader surfaces any fragment that is non-translatable but meaningful,
rather than hiding it in the skeleton. This rule applies to an equation in the
same way as to a code block or a caption
([the format system](../engine/format-system.md)). If an equation is hidden as
opaque data, its context is lost.

**Math can contain translatable prose.** OMML marks upright natural-language
text inside an equation with a normal-text element. Examples are "where"
clauses, "otherwise" branches and spelled-out units that an author writes
beside the symbols. This prose needs translation. The symbolic typography
around it does not. Translating the prose and keeping the structure exact is a
problem at the level of parts of the equation, so the design handles each
prose span separately.

**Conversion is tolerant and lossy.** OMML to LaTeX is a projection between
two notations that cover different constructs. If the converter does not model
a construct, it must degrade gracefully and not fail the document read. Its
result is never treated as the original. The original OMML stays the source of
truth, and the round trip replays the original, never a re-serialization of
the AST. For this reason, an approximation in the converter cannot damage a
document. The same conversion also runs in the browser labs, where cgo is not
available, so the converter is pure Go with no native dependency.

## Converter {#the-converter}

`core/math` reads OMML once into a tree of `Exp` nodes and serializes that
tree to any number of target notations. `Exp` is a sealed interface: a closed
union of concrete node types, marked by an unexported method. The node types
are numbers, identifiers, operators, fractions, scripts, radicals, n-ary
operators, delimited groups, matrices, accents and group characters.

`FromOMML` parses the markup into a `Math` value. A `Math` value serializes to
Presentation MathML and to LaTeX, and returns its natural-language prose in
reading order.
[The OMML math note](/contribute/implementation/multilingual/omml-math#public-api-surface)
lists the signatures.

`FromOMML` is tolerant by design. For an element it does not model, it returns
a best-effort node and does not fail. A partial conversion therefore never
breaks a document read. It returns an error only for malformed XML.
[The coverage-gap ledger](/contribute/implementation/multilingual/omml-math#coverage-gap-ledger)
records the known coverage approximations.

Translation of the embedded prose does not use the AST. A separate,
byte-oriented engine works directly on the raw OMML, so it keeps every
non-prose byte exactly. It lists each prose span with its byte offsets in the
raw markup. It then splices translations into those spans in document order
([the OMML math note](/contribute/implementation/multilingual/omml-math#the-nor-splice-algorithm)).

The splice replaces the CharData of each prose span with its translation, in
document order. It XML-escapes the replacement and copies every other byte
verbatim. If the slice of translations is empty or short, the remaining spans
stay untouched, so a no-op call returns the input unchanged. The splice never
passes the markup through a serializer, and this guarantees that the math
structure stays intact.

## Capture and surfacing {#capture-and-surface}

The OpenXML reader captures an OMML subtree as a paragraph-opaque sentinel
run. The raw markup is stored verbatim in the placeholder's data. How the
reader then surfaces the equation depends on its position in the paragraph:

| Position | Surfaced as | Carrier |
| --- | --- | --- |
| **Inline**, beside the paragraph's own text | a placeholder run (type `struct:opaque-para-child`, subtype `openxml:oMath`) | `Ph.Data` (raw OMML) + `Ph.Equiv` (delimited LaTeX) + `Ph.Disp` (bare LaTeX) |
| **Standalone**, a paragraph that contains only the equation | a detached non-translatable formula block | a placeholder run with the same data, equiv and disp |

The conversion produces two renderings from the captured markup. `Equiv` is
LaTeX wrapped in Markdown math delimiters, for writers that need a
self-delimiting form. `Disp` is the bare LaTeX, for writers that supply their
own math context. Both are stored in the placeholder's own fields and are
never mixed into its data.

The skeleton does **not** reference the standalone formula block. The
paragraph's bytes, or its sub-skeleton (below), already round-trip from the
skeleton. The detached block exists only to pass the formula to exports. The
reader's non-translatable-content setting controls surfacing, and it is on by
default. When it is off, the renderings are empty, the reader emits no
standalone block, and the writer replays the markup verbatim from the
skeleton.

## Parity-safe carriers {#the-carriers-are-parity-safe}

The canonical parity projection excludes the placeholder's equivalence and
display fields, and a block's semantic role
([Parity with the Okapi Framework](../assurance/parity.md)). So adding portable
renderings to a placeholder and tagging a block as a formula leaves
head-to-head output byte-identical. The parity runner also turns the
surfacing setting off, so the setting has no effect on the comparison.

Separately, the byte-exact document round trip replays the placeholder's raw
data and never a re-serialization of the AST. The converter's approximations
therefore cannot corrupt a document.
[Parity with the Okapi Framework](../assurance/parity.md) defines the full
projection contract. This page states only that these three fields are
parity-safe carriers.

## Translatable prose inside an equation {#translatable-prose-inside-an-equation}

When an equation contains prose, the reader writes it to the skeleton as a
**sub-skeleton**. A sub-skeleton is a sequence of verbatim markup segments and
skeleton references. Each reference points to one translatable block per
prose span. The contract has two parts:

- **Untranslated**: each reference resolves to its block's source text. The
  writer XML-escapes it back into place and reproduces the original equation
  byte for byte.
- **Translated**: the reference resolves to the target, and the writer splices
  the translation into place. The math structure around it is untouched.

The reader validates the offsets (monotonic and in range) before it emits any
block. If they are invalid, the reader writes the equation verbatim instead.
A malformed capture then loses the translatability of that one equation and
nothing else.

The sub-skeleton mechanism belongs to
[the format system](../engine/format-system.md) and the
[Skeleton Store](/contribute/implementation/engine/skeleton-store) note. This
decision sets only the contract: the prose is translatable and the math stays
byte-exact.

## Cross-format rendering {#cross-format-rendering}

The portable renderings are stored on the placeholder. So an equation survives
format-to-format conversion ([Toolbox utilities](../surfaces/toolbox.md)) and
appears in each target's own math notation:

- **Markdown** output contains the delimited form: LaTeX inside Markdown math
  delimiters.
- **DocLang** output contains the bare form inside a formula element, as that
  format requires.

Both writers **skip** the prose blocks. The prose is already inside the
formula's LaTeX as a text group, so writing the spans again would duplicate
it.

Input works the same way. The Markdown reader reads inline math as an inline
code run whose data contains the MathML markup. Editors and preview can then
recognize math that was written in one format when it appears in another.

## Related {#related}

- [The content model](../foundations/content-model.md): the placeholder equivalence and display fields, semantic roles, and the inline math vocabulary these carriers use
- [The format system](../engine/format-system.md): the skeleton and the sub-skeleton mechanism, and the surfacing of non-translatable content
- [The toolbox](../surfaces/toolbox.md): the cross-format conversion that renders equations into each target's math notation
- [Parity](../assurance/parity.md): why the parity projection excludes these carriers
- [OMML math](/contribute/implementation/multilingual/omml-math): the coverage-approximation ledger, the AST node mapping, and the splice algorithm in detail

## Implementation notes {#implementation-notes}

- [OMML Math Conversion](../../implementation/multilingual/omml-math.md): the converter, the nor-splice algorithm, the API and the coverage-gap ledger
