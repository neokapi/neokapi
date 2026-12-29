#!/bin/sh
# Draws the first page of the Word file before and after the change, as
# LibreOffice draws it, and serves the folder. Arguments: the port.
set -e
profile=$(mktemp -d)
size='{"PixelWidth":{"type":"long","value":"2480"},"PixelHeight":{"type":"long","value":"3508"}}'
cp announcement.docx film/after.docx
for page in before after; do
  [ -f "film/$page.png" ] || soffice "-env:UserInstallation=file://$profile/lo" --headless \
    --convert-to "png:writer_png_Export:$size" --outdir film "film/$page.docx" >/dev/null 2>&1
done
# The harness stops this server with a kill, so the profile goes before it starts.
rm -rf "$profile"
python3 -m http.server --bind 127.0.0.1 "$1"
