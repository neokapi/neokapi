#!/usr/bin/env bash
# Run a Maestro command and report which app window each touch reached.
#
#   e2e/touch-windows.sh "$SIM" maestro --device "$SIM" test ... e2e/reject.yaml
#
# UIKit logs every touch it delivers ("Sending UIEvent ... to window: <UIWindow:
# 0x...>"). In a passing run every touch goes to the app's one window. A run
# whose touches split across two windows lost a touch to a window that appeared
# over the app, the symptom tracked in #4361 (Maestro lost-touch flake).
set -uo pipefail
sim=$1
shift
log=$(mktemp -t touch-windows)
xcrun simctl spawn "$sim" log stream --style compact --level debug \
  --predicate 'process == "Bowrain" AND category == "EventDispatch"' >"$log" 2>/dev/null &
stream=$!
sleep 1
"$@"
rc=$?
kill "$stream" 2>/dev/null
wait "$stream" 2>/dev/null
echo "touches by window:"
grep -o 'to window: <[A-Za-z_.]*: 0x[0-9a-f]*' "$log" | uniq -c
windows=$(grep -o 'to window: <[A-Za-z_.]*: 0x[0-9a-f]*' "$log" | sort -u | wc -l | tr -d ' ')
rm -f "$log"
[ "$windows" -gt 1 ] && echo "touches reached $windows windows: see #4361 (Maestro lost-touch flake)"
exit $rc
