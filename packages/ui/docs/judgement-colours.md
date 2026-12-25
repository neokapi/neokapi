# Judgement colours

Kapi Desktop and the Bowrain platform show the same acts to the same people.
Approving a translation is one act, whichever surface the reviewer happens to be
on, so it is one colour. This file says which colour carries which judgement.
The values live in `src/styles/semantic-colors.css`, which both apps import
alongside their own palette.

## The four button variants that carry a judgement

| Act | Variant | Examples |
| --- | --- | --- |
| Accept and move forward | `success` | Approve, Publish, Merge, Accept suggestion |
| Hand back to a person | `warning` | Send back, Request changes, Needs attention, Unblock |
| Remove or undo something | `destructive` | Reject, Delete, Discard, Revoke, Cancel run |
| The page's main forward action | `default` | Run, Save, Create, Continue |

`default` is the primary colour, and a page gets one of it. It marks the single
thing the page exists to do, so a second primary button on the same view means
one of the two is really a `secondary`, a `success` or a `ghost`.

`success` and `warning` are for judgements a person makes, not for reporting
state. A green Approve button says "approving is what you do here"; a green
badge saying "Established" reports what already happened. Both are green, and
only the first is a button.

Everything else stays on `secondary`, `outline` and `ghost`. A button with no
judgement in it does not need a hue to say so.

## Status, and the two ladders

`StatusBadge` draws both ladders on one scale, so a reader who has learnt one
can read the other:

| Rung | Content ladder | Source ladder | Tone |
| --- | --- | --- | --- |
| Below the ladder | `not-started` | | muted |
| Bottom | `draft` | | muted |
| Middle | `translated` | `written` | neutral |
| Established by a person | `established` | `established` | filled green |

`blocked` and `attention` sit on neither ladder and take warning, because
something is waiting for a person. The two-rung source ladder skips the bottom
stop, which keeps `written` and `translated` the same colour and `established`
one colour on both ladders.

Statuses are the wire values, hyphen and all (`not-started`, never
`not_started`), so a caller hands the badge whatever the API returned.

## Warning ink

`--warning` is a fill: an amber light enough to carry dark ink on a Send back
button or a highlight. As ink on a light ground it reads at about 2.2:1, so
amber text and icons take `--warning-ink` (`text-warning-ink`), a darker amber
that reads at 5.4:1 or better on both app palettes. In the dark theme the two
are close, because amber is legible on a dark ground as it is.

The needs-you count in `StatRow`, a disagreement's `KindIcon`,
`findingToneTextClass("warning")` and `Badge` with `variant="warning"` all write
in it. The warning badge is the chip for something waiting on a person, such as
"1 needs you": the amber border and the amber ink, with no fill. A surface takes
one of these and never mixes the amber itself.

## Coordinate axes

`CoordinateChip` gives each axis of a context coordinate a hue and an icon:
product is warm red, channel is blue, brand is violet, language is teal. An axis
a `kapi.yaml` invented takes the neutral tint under a generic mark. The hues come
from the same prism ramp as the entity marks, so a chip rail and a marked-up
source paragraph belong to one drawing.

The hue is a shorthand, so the axis name is always spelt out in the chip's
tooltip and accessible name ("Channel: reference"). Nobody has to learn the
colours to read the page.

## Actors

`ActorMark` gives each assistant host a tint, an ink and a border, the
`--actor-*` tokens: `bg-actor-codex text-actor-codex-foreground
border-actor-codex-border` for Codex, and the same three for Claude Code, Claude
Desktop, Cursor and VS Code. They come from the prism ramp at the same steps as
the coordinate axes, so a mark beside a chip reads as one drawing. A person, a
sync and an actor this build does not know take the axis neutral. As with the
axes, the hue is a shorthand, and the mark's tooltip spells out the name.

## Languages

A language is shown by name with its tag beside it in muted monospace, resolved
in the language the reader is reading: "French (France) fr-FR", or
"fransk (Frankrike) fr-FR" for a Norwegian reader. `LocaleLabel` is that
rendering, and `formatLocale` is the same resolution outside React.

Where a name does not fit, `compact` draws the tag alone and puts the name in
the tooltip. The tag itself is rendered exactly as it was given: case carries
meaning in BCP 47, so `zh-Hant` and `sr-Latn-RS` never take an `uppercase`
class.

## Times

An instant is shown the way a language is: rendered for the reader, exact in the
tooltip. `When` draws a `<time>` carrying the ISO instant in `dateTime`, the date
and time in the reader's own language as its text, and the full instant with its
zone as the title. `formatWhen` is the same resolution outside React, and
`relative` gives it the "3 minutes ago" form for a feed. An ISO string reaches a
reader through one of those and never as itself.

## Context is neutral; judgement carries the severity

A review surface draws two different things. The layers above the verdict say
what the model was told: the coordinates a unit sits at, the voice profile in
force, the term rules bound at the point, what the content memory already holds.
The verdict says what was found in this unit.

Only the verdict takes a severity colour. Term rules on a Point card render in a
neutral chip whatever their `severity`, with the bite ("blocks approval" /
"warns only") in the tooltip and a do-not-translate rule marked by a lock rather
than by a fill. A red chip there reads as a defect, and a rule resolved from a
terms store carries no severity at all, so painting by severity turned a whole
card into a wall of red pairs a reviewer had nothing to do about. The findings
in `ReviewJudgement.Findings` and `AIFindings` are where a term rule turns red,
because a finding says this unit broke one.

The same holds for the other context a review page shows: a prior approval whose
governing context has moved is marked in muted ink, and the wording currently in
force under an AI proposal is drawn on a neutral ground rather than as the
rejected half of a diff.

## Findings severity

Findings have their own scale, which answers how much a finding matters rather
than what a person is being asked to do. It is `core/check.Severity`, and the
weights say what each rung means:

| Severity | Weight | What it says | Tone |
| --- | --- | --- | --- |
| `critical` | 25 | Release blocking (a translated do-not-translate term, a dropped placeholder) | destructive |
| `major` | 5 | A clear violation a reviewer would act on | destructive |
| `minor` | 1 | A style nit or a soft preference | warning |
| `neutral` | 0 | Informational | muted |

`findingSeverityTone` is that mapping, and `findingToneBadgeClass` paints it.
Both apps read them, so the same word from the same checker is the same colour
on either surface. A severity this build does not know takes the muted tone: a
rung nobody has heard of has said nothing about how hard it bites.

Inside rendered content the same tone is a mark rather than a badge:
`findingToneMarkClass` gives a finding's span a tinted fill and an underline in
the tone, over the document's own ink. `FindingSnippet` draws a finding that way
on a card, and the preview kit's `highlights` draw it on the opened document,
with the finding the reader came for underlined solidly and the others dimmed.
The words a checker meant are marked the same on the card and in the document,
on either surface.

The server's check API grades its own issues `error` | `warning`, which
`checkIssueTone` maps onto the same three tones, so a surface listing check
issues beside voice findings paints one list.

The scale stays separate from the button variants above. A red Reject button and
a red error count on the same row would otherwise mean different things by the
same colour: one is the act offered, the other the verdict already reached.

## Contrast

Every pair in `semantic-colors.css` clears WCAG AA (4.5:1) for text at its
intended use, in light and dark. The green is darker than a green picked by eye,
because green at a comfortable lightness carries too much luminance to hold
white text, and the platform reads `--success` as ink on the page about as often
as it fills a button. Check a new pair before adding it: an amber fill wants
dark ink, a green fill wants white ink in light mode and dark ink in dark mode.
