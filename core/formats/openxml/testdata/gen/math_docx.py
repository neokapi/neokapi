# /// script
# requires-python = ">=3.11"
# ///
"""Write testdata/math_block.docx and testdata/math_inline.docx.

The generator sits in testdata/gen/ because the validity tests open every file
directly under testdata/ as a package.

math_block.docx has two equations in paragraphs of their own, each the only
child of its paragraph, between two paragraphs of text, and a creator in its
core properties. math_inline.docx has two equations inside paragraphs of text,
among what else a letter from Word holds: formatted runs, a hyperlink, a
bookmark, a footnote, a comment, tracked changes, lists, a table, a picture, an
embedded workbook, a header, a footer and two columns. The markup is written the way Word writes it.

    uv run core/formats/openxml/testdata/gen/math_docx.py
"""

import io
import pathlib
import struct
import zipfile
import zlib

HERE = pathlib.Path(__file__).resolve().parent
OFFICE = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
PACKAGE = "http://schemas.openxmlformats.org/package/2006"
NAMESPACES = (
    'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" '
    'xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math" '
    'xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" '
    'xmlns:v="urn:schemas-microsoft-com:vml" xmlns:o="urn:schemas-microsoft-com:office:office" '
    f'xmlns:r="{OFFICE}"'
)
HEAD = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n'
CAMBRIA = '<w:rPr><w:rFonts w:ascii="Cambria Math" w:hAnsi="Cambria Math"/></w:rPr>'
CTRL = f"<m:ctrlPr>{CAMBRIA}</m:ctrlPr>"


# Equations.


def mr(text: str, plain: bool = False) -> str:
    style = '<m:rPr><m:sty m:val="p"/></m:rPr>' if plain else ""
    return f"<m:r>{style}{CAMBRIA}<m:t>{text}</m:t></m:r>"


def script(kind: str, base: str, part: str) -> str:
    """kind is sSup or sSub."""
    at = kind[1:].lower()
    return f"<m:{kind}><m:{kind}Pr>{CTRL}</m:{kind}Pr><m:e>{base}</m:e><m:{at}>{part}</m:{at}></m:{kind}>"


def fraction(over: str, under: str, bar: bool = True) -> str:
    kind = "" if bar else '<m:type m:val="noBar"/>'
    return f"<m:f><m:fPr>{kind}{CTRL}</m:fPr><m:num>{over}</m:num><m:den>{under}</m:den></m:f>"


def brackets(inner: str, left: str = "", right: str = "") -> str:
    ends = f'<m:begChr m:val="{left}"/><m:endChr m:val="{right}"/>' if left else ""
    return f"<m:d><m:dPr>{ends}{CTRL}</m:dPr><m:e>{inner}</m:e></m:d>"


def function(name: str, of: str) -> str:
    return f"<m:func><m:funcPr>{CTRL}</m:funcPr><m:fName>{mr(name, plain=True)}</m:fName><m:e>{of}</m:e></m:func>"


def total(low: str, high: str, of: str) -> str:
    return (
        f'<m:nary><m:naryPr><m:chr m:val="∑"/><m:grow m:val="on"/>{CTRL}</m:naryPr>'
        f"<m:sub>{low}</m:sub><m:sup>{high}</m:sup><m:e>{of}</m:e></m:nary>"
    )


def integral(of: str) -> str:
    return (
        '<m:nary><m:naryPr><m:limLoc m:val="undOvr"/><m:subHide m:val="on"/><m:supHide m:val="on"/>'
        f"{CTRL}</m:naryPr><m:sub/><m:sup/><m:e>{of}</m:e></m:nary>"
    )


# Paragraphs.


def run(text: str, props: str = "") -> str:
    if props:
        props = f"<w:rPr>{props}</w:rPr>"
    return f'<w:r>{props}<w:t xml:space="preserve">{text}</w:t></w:r>'


def para(*content: str, props: str = "") -> str:
    if props:
        props = f"<w:pPr>{props}</w:pPr>"
    return f"<w:p>{props}{''.join(content)}</w:p>"


def item(text: str, numbering: int, level: int = 0) -> str:
    return para(
        run(text),
        props=f'<w:pStyle w:val="ListParagraph"/><w:numPr><w:ilvl w:val="{level}"/><w:numId w:val="{numbering}"/></w:numPr>',
    )


PAGE = '<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="708" w:footer="708" w:gutter="0"/>'


def block_document() -> str:
    # The height of the tide as a sum of its waves, and the share of one wave.
    height = (
        mr("h")
        + brackets(mr("t"))
        + mr("=")
        + total(
            mr("k=0"),
            mr("n"),
            script("sSub", mr("a"), mr("k"))
            + function("cos", brackets(script("sSub", mr("w"), mr("k")) + mr("t"))),
        )
    )
    share = (
        script("sSup", brackets(mr("a+b")), mr("n"))
        + mr("=")
        + total(
            mr("k=0"),
            mr("n"),
            brackets(fraction(mr("n"), mr("k"), bar=False))
            + script("sSup", mr("a"), mr("k"))
            + script("sSup", mr("b"), mr("n-k")),
        )
        + mr("+")
        + fraction(mr("1"), mr("n"))
    )
    display = "<m:oMathPara><m:oMath>{}</m:oMath></m:oMathPara>"
    return (
        f"<w:document {NAMESPACES}><w:body>"
        + para(run("The harbour tables give the height of the tide for every hour of the year."))
        + para(display.format(height))
        + para(run("Each wave in the sum has a height of its own and a speed of its own."))
        + para(display.format(share))
        + f'<w:sectPr>{PAGE}<w:cols w:space="708"/></w:sectPr></w:body></w:document>'
    )


def picture() -> str:
    main = "http://schemas.openxmlformats.org/drawingml/2006/main"
    pic = "http://schemas.openxmlformats.org/drawingml/2006/picture"
    return (
        '<w:r><w:drawing><wp:anchor distT="0" distB="0" distL="114300" distR="114300" simplePos="0" relativeHeight="251658240" behindDoc="0" locked="0" layoutInCell="1" allowOverlap="1">'
        '<wp:simplePos x="0" y="0"/><wp:positionH relativeFrom="column"><wp:posOffset>0</wp:posOffset></wp:positionH>'
        '<wp:positionV relativeFrom="paragraph"><wp:posOffset>0</wp:posOffset></wp:positionV>'
        '<wp:extent cx="457200" cy="457200"/><wp:effectExtent l="0" t="0" r="0" b="0"/><wp:wrapSquare wrapText="bothSides"/>'
        '<wp:docPr id="1" name="Picture 1" descr="A grey square"/><wp:cNvGraphicFramePr/>'
        f'<a:graphic xmlns:a="{main}"><a:graphicData uri="{pic}"><pic:pic xmlns:pic="{pic}">'
        '<pic:nvPicPr><pic:cNvPr id="0" name="grey.png"/><pic:cNvPicPr/></pic:nvPicPr>'
        '<pic:blipFill><a:blip r:embed="rIdPicture"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>'
        '<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="457200" cy="457200"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>'
        "</pic:pic></a:graphicData></a:graphic></wp:anchor></w:drawing></w:r>"
    )


def embedded_workbook() -> str:
    return (
        '<w:r><w:object w:dxaOrig="1440" w:dyaOrig="720"><v:shapetype id="_x0000_t75" coordsize="21600,21600" o:spt="75" o:preferrelative="t" path="m,l,21600r21600,l21600,xe" filled="f" stroked="f">'
        '<v:stroke joinstyle="miter"/><v:path o:extrusionok="f" gradientshapeok="t" o:connecttype="rect"/><o:lock v:ext="edit" aspectratio="t"/></v:shapetype>'
        '<v:shape id="_x0000_i1025" type="#_x0000_t75" style="width:72pt;height:36pt" o:ole=""><v:imagedata r:id="rIdPicture" o:title=""/></v:shape>'
        '<o:OLEObject Type="Embed" ProgID="Excel.Sheet.12" ShapeID="_x0000_i1025" DrawAspect="Content" ObjectID="_1" r:id="rIdWorkbook"/></w:object></w:r>'
    )


def inline_document() -> str:
    drag = integral(
        fraction(mr("dx"), mr("x"))
        + mr("=")
        + function("ln", brackets(mr("x"), "|", "|") + mr("+C"))
    )
    area = mr("A=") + script("sSup", mr("r"), mr("2"))
    cell = '<w:tc><w:tcPr><w:tcW w:w="4508" w:type="dxa"/></w:tcPr>{}</w:tc>'
    link = '<w:rStyle w:val="Hyperlink"/>'

    def row(*texts: str) -> str:
        return "<w:tr>" + "".join(cell.format(para(run(t))) for t in texts) + "</w:tr>"

    edge = "".join(f'<w:{side} w:val="single" w:sz="4" w:space="1" w:color="1F4E79"/>' for side in ("top", "left", "bottom", "right"))
    running = '<w:headerReference w:type="default" r:id="rIdHeader"/><w:footerReference w:type="default" r:id="rIdFooter"/>'
    return (
        f"<w:document {NAMESPACES}><w:body>"
        + para(run("Notes on the mooring lines"), props='<w:pStyle w:val="Heading1"/>')
        + para(
            run("A line can be "), run("new", "<w:b/>"), run(", "), run("worn", "<w:i/>"), run(", "), run("spliced", '<w:u w:val="single"/>'),
            run(" or "), run("cut", "<w:strike/>"), run(". The limit is 12 m"), run("3", '<w:vertAlign w:val="superscript"/>'),
            run(" for H"), run("2", '<w:vertAlign w:val="subscript"/>'), run("O. Marks are "), run("small", "<w:smallCaps/>"), run(", "),
            run("tall", "<w:caps/>"), run(", "), run("red", '<w:color w:val="C00000"/>'), run(", "), run("yellow", '<w:highlight w:val="yellow"/>'),
            run(" or "), run("narrow", '<w:rFonts w:ascii="Arial" w:hAnsi="Arial"/><w:sz w:val="16"/>'), run("."),
        )
        + para(
            run("Read "),
            f'<w:hyperlink r:id="rIdLink" w:history="1">{run("the harbour rules", link)}</w:hyperlink>',
            run(" or go to "),
            f'<w:hyperlink w:anchor="steps" w:history="1">{run("the steps", link)}</w:hyperlink>',
            run(". The office keeps a copy."),
            '<w:r><w:rPr><w:vertAlign w:val="superscript"/></w:rPr><w:footnoteReference w:id="1"/></w:r>',
        )
        + para(
            run("The guard "),
            '<w:del w:id="10" w:author="neokapi" w:date="2026-09-01T09:00:00Z"><w:r><w:delText xml:space="preserve">looks at </w:delText></w:r></w:del>',
            f'<w:ins w:id="11" w:author="neokapi" w:date="2026-09-01T09:00:00Z">{run("checks ")}</w:ins>',
            '<w:commentRangeStart w:id="1"/>', run("every line"), '<w:commentRangeEnd w:id="1"/>',
            '<w:r><w:commentReference w:id="1"/></w:r>', run(" twice a day."),
        )
        + para(run("The wear of a line follows an integral: "), f"<m:oMath>{drag}</m:oMath>", run(" for each metre."))
        + para(run("The area of its cut follows a square: "), f"<m:oMath>{area}</m:oMath>")
        + para(run("This paragraph is indented on both sides."), props='<w:ind w:left="1440" w:right="1440"/>')
        + para(run("This paragraph is in the middle."), props='<w:jc w:val="center"/>')
        + para(run("This paragraph has a border."), props=f"<w:pBdr>{edge}</w:pBdr>")
        + para('<w:bookmarkStart w:id="0" w:name="steps"/>', run("Steps:"), '<w:bookmarkEnd w:id="0"/>')
        + item("Loosen the line", 1) + item("Wash it", 1) + item("Dry it", 1)
        + para(run("Lines in store:"))
        + item("Rope", 2) + item("Hemp", 2, 1) + item("Nylon", 2, 1) + item("Wire", 2)
        + '<w:tbl><w:tblPr><w:tblW w:w="0" w:type="auto"/></w:tblPr><w:tblGrid><w:gridCol w:w="4508"/><w:gridCol w:w="4508"/></w:tblGrid>'
        + row("Berth", "Lines") + row("North", "Four") + "</w:tbl>"
        + para('<w:r><w:br w:type="page"/></w:r>', props=f"<w:sectPr>{running}{PAGE}</w:sectPr>")
        + para(
            run("This text stands in two columns. The first one holds the names of the boats, and the second one the days they come in."),
            props=f'<w:sectPr><w:type w:val="continuous"/>{PAGE}<w:cols w:num="2" w:space="708"/></w:sectPr>',
        )
        + para(picture(), run("A picture stands beside this text."))
        + para(run("The prices are in a workbook: "), embedded_workbook())
        + f'<w:sectPr><w:type w:val="continuous"/>{PAGE}<w:cols w:space="708"/></w:sectPr></w:body></w:document>'
    )


# Parts around the document.


def styles() -> str:
    def style(kind: str, name: str, props: str, default: str = "") -> str:
        return f'<w:style w:type="{kind}"{default} w:styleId="{name.replace(" ", "")}"><w:name w:val="{name}"/>{props}</w:style>'

    return (
        f"<w:styles {NAMESPACES}>"
        + style("paragraph", "Normal", "<w:qFormat/>", ' w:default="1"')
        + style("paragraph", "Heading 1", '<w:basedOn w:val="Normal"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr><w:rPr><w:b/><w:sz w:val="32"/></w:rPr>')
        + style("paragraph", "List Paragraph", '<w:basedOn w:val="Normal"/><w:pPr><w:ind w:left="720"/></w:pPr>')
        + style("character", "Hyperlink", '<w:rPr><w:color w:val="0563C1"/><w:u w:val="single"/></w:rPr>')
        + "</w:styles>"
    )


def numbering() -> str:
    def level(at: int, kind: str, text: str) -> str:
        return f'<w:lvl w:ilvl="{at}"><w:start w:val="1"/><w:numFmt w:val="{kind}"/><w:lvlText w:val="{text}"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="{720 * (at + 1)}" w:hanging="360"/></w:pPr></w:lvl>'

    return (
        f"<w:numbering {NAMESPACES}>"
        + f'<w:abstractNum w:abstractNumId="0">{level(0, "decimal", "%1.")}</w:abstractNum>'
        + f'<w:abstractNum w:abstractNumId="1">{level(0, "bullet", "•")}{level(1, "bullet", "◦")}</w:abstractNum>'
        + '<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num><w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num></w:numbering>'
    )


def grey_png() -> bytes:
    def chunk(kind: bytes, data: bytes) -> bytes:
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", struct.pack(">IIBBBBB", 1, 1, 8, 0, 0, 0, 0))
        + chunk(b"IDAT", zlib.compress(b"\x00\x80", 9))
        + chunk(b"IEND", b"")
    )


def zipped(files: dict[str, str | bytes]) -> bytes:
    out = io.BytesIO()
    with zipfile.ZipFile(out, "w") as package:
        for path, content in files.items():
            info = zipfile.ZipInfo(path, date_time=(1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            package.writestr(info, content)
    return out.getvalue()


def workbook() -> bytes:
    kind = "application/vnd.openxmlformats-officedocument.spreadsheetml"
    sheet = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
    rel = f'<Relationships xmlns="{PACKAGE}/relationships"><Relationship Id="rId1" Type="{OFFICE}/{{}}" Target="{{}}"/></Relationships>'
    return zipped(
        {
            "[Content_Types].xml": HEAD
            + f'<Types xmlns="{PACKAGE}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
            f'<Override PartName="/xl/workbook.xml" ContentType="{kind}.sheet.main+xml"/>'
            f'<Override PartName="/xl/worksheets/sheet1.xml" ContentType="{kind}.worksheet+xml"/></Types>',
            "_rels/.rels": HEAD + rel.format("officeDocument", "xl/workbook.xml"),
            "xl/workbook.xml": HEAD + f'<workbook xmlns="{sheet}" xmlns:r="{OFFICE}"><sheets><sheet name="Prices" sheetId="1" r:id="rId1"/></sheets></workbook>',
            "xl/_rels/workbook.xml.rels": HEAD + rel.format("worksheet", "worksheets/sheet1.xml"),
            "xl/worksheets/sheet1.xml": HEAD
            + f'<worksheet xmlns="{sheet}"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Rope</t></is></c><c r="B1"><v>12</v></c></row></sheetData></worksheet>',
        }
    )


def core(title: str) -> str:
    return (
        f'<cp:coreProperties xmlns:cp="{PACKAGE}/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" '
        'xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">'
        f"<dc:title>{title}</dc:title><dc:creator>Harbour Office</dc:creator><cp:lastModifiedBy>neokapi</cp:lastModifiedBy>"
        '<dcterms:created xsi:type="dcterms:W3CDTF">2026-09-01T09:00:00Z</dcterms:created>'
        '<dcterms:modified xsi:type="dcterms:W3CDTF">2026-09-01T09:00:00Z</dcterms:modified></cp:coreProperties>'
    )


def write(name: str, document: str, title: str, parts: dict[str, tuple[str, str, str | bytes]], links: str = "") -> None:
    """parts maps a relationship id to the kind, the path below word/ and the content of a part."""
    word = "application/vnd.openxmlformats-officedocument.wordprocessingml"
    parts = {"rIdStyles": ("styles", "styles.xml", styles()), **parts}
    overrides = f'<Override PartName="/word/document.xml" ContentType="{word}.document.main+xml"/>'
    rels = ""
    files: dict[str, str | bytes] = {}
    for key, (kind, path, content) in parts.items():
        rels += f'<Relationship Id="{key}" Type="{OFFICE}/{kind}" Target="{path}"/>'
        files[f"word/{path}"] = HEAD + content if isinstance(content, str) else content
        if isinstance(content, str):
            overrides += f'<Override PartName="/word/{path}" ContentType="{word}.{kind}+xml"/>'
    files = {
        "[Content_Types].xml": HEAD
        + f'<Types xmlns="{PACKAGE}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
        '<Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/>'
        '<Default Extension="xlsx" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"/>'
        + overrides
        + '<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>',
        "_rels/.rels": HEAD
        + f'<Relationships xmlns="{PACKAGE}/relationships"><Relationship Id="rId1" Type="{OFFICE}/officeDocument" Target="word/document.xml"/>'
        f'<Relationship Id="rId2" Type="{PACKAGE}/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>',
        "word/document.xml": HEAD + document,
        "word/_rels/document.xml.rels": HEAD + f'<Relationships xmlns="{PACKAGE}/relationships">{rels}{links}</Relationships>',
        **files,
        "docProps/core.xml": HEAD + core(title),
    }
    out = HERE.parent / name
    out.write_bytes(zipped(files))
    print("wrote", out)


def main() -> None:
    write("math_block.docx", block_document(), "Tide tables", {})
    note = '<w:footnote w:type="{0}" w:id="{1}"><w:p><w:r><w:{0}/></w:r></w:p></w:footnote>'
    write(
        "math_inline.docx",
        inline_document(),
        "Mooring lines",
        {
            "rIdNumbering": ("numbering", "numbering.xml", numbering()),
            "rIdHeader": ("header", "header1.xml", f"<w:hdr {NAMESPACES}>{para(run('Harbour office'))}</w:hdr>"),
            "rIdFooter": ("footer", "footer1.xml", f"<w:ftr {NAMESPACES}>{para(run('Ask at the gate'))}</w:ftr>"),
            "rIdFootnotes": (
                "footnotes",
                "footnotes.xml",
                f"<w:footnotes {NAMESPACES}>{note.format('separator', -1)}{note.format('continuationSeparator', 0)}"
                f'<w:footnote w:id="1">{para("<w:r><w:footnoteRef/></w:r>", run(" The copy is on the first floor."))}</w:footnote></w:footnotes>',
            ),
            "rIdComments": (
                "comments",
                "comments.xml",
                f'<w:comments {NAMESPACES}><w:comment w:id="1" w:author="neokapi" w:date="2026-09-01T09:00:00Z" w:initials="n">{para(run("The wires too."))}</w:comment></w:comments>',
            ),
            "rIdPicture": ("image", "media/grey.png", grey_png()),
            "rIdWorkbook": ("package", "embeddings/prices.xlsx", workbook()),
        },
        links=f'<Relationship Id="rIdLink" Type="{OFFICE}/hyperlink" Target="https://example.com/rules" TargetMode="External"/>',
    )


if __name__ == "__main__":
    main()
