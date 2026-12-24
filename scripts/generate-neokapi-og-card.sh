#!/usr/bin/env bash
#
# Draw the neokapi site's social card, web/static/img/og-card.png (1200x630):
# the mascot, the name, and neokapi's line from packaging/product-lines.json.
# Link previews show it for every page without an image of its own.
#
# rsvg-convert draws the text with the system's fonts, so run it on macOS,
# where Helvetica Neue is installed.
#
# Requires: rsvg-convert (librsvg), ImageMagick (magick), Python 3.
set -euo pipefail

cd "$(dirname "$0")/.."

for tool in rsvg-convert magick python3; do
  command -v "$tool" >/dev/null || { echo "Error: $tool is required" >&2; exit 1; }
done

OUT="web/static/img/og-card.png"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

magick web/assets/neokapi-logo.png -resize 440x440 -strip "$TMP/mascot.png"

python3 - "$TMP" <<'PY'
import base64, html, json, sys, textwrap

tmp = sys.argv[1]
line = json.load(open("packaging/product-lines.json", encoding="utf-8"))["neokapi"]["line"]
mascot = base64.b64encode(open(f"{tmp}/mascot.png", "rb").read()).decode()
rows = "".join(
    f'<tspan x="562" dy="{0 if i == 0 else 47}">{html.escape(row)}</tspan>'
    for i, row in enumerate(textwrap.wrap(line, 24))
)
open(f"{tmp}/card.svg", "w", encoding="utf-8").write(f"""\
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="1200" height="630">
  <defs>
    <linearGradient id="sky" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0" stop-color="#12213c"/><stop offset="1" stop-color="#0b1018"/>
    </linearGradient>
    <radialGradient id="glow">
      <stop offset="0" stop-color="#1c5a5c" stop-opacity="0.75"/><stop offset="1" stop-color="#1c5a5c" stop-opacity="0"/>
    </radialGradient>
  </defs>
  <rect width="1200" height="630" fill="url(#sky)"/>
  <circle cx="274" cy="322" r="330" fill="url(#glow)"/>
  <image x="54" y="100" width="440" height="440" xlink:href="data:image/png;base64,{mascot}"/>
  <g font-family="Helvetica Neue, Helvetica, Arial, sans-serif">
    <text x="558" y="300" font-size="104" font-weight="700" fill="#ffffff">neokapi</text>
    <rect x="562" y="324" width="116" height="6" rx="3" fill="#2cc3a3"/>
    <text y="400" font-size="35" fill="#a9b7cd">{rows}</text>
    <text x="562" y="520" font-size="26" font-weight="700" fill="#2cc3a3">neokapi.github.io</text>
  </g>
</svg>
""")
PY

rsvg-convert -w 1200 -h 630 "$TMP/card.svg" -o "$TMP/card.png"
if command -v pngquant >/dev/null; then
  pngquant --quality=80-98 --speed=1 --strip --force --output "$OUT" "$TMP/card.png"
else
  cp "$TMP/card.png" "$OUT"
fi
echo "wrote $OUT"
