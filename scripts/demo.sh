#!/bin/sh
# Copyright 2026, Dario Casalinuovo.
# SPDX-License-Identifier: LGPL-2.1-or-later
#
# Local demo: a private data dir under .demo/, a junocode config for the
# OpenCode Go endpoint, a demo project and workflow, then junoworks on
# 127.0.0.1 with a supervised junocode daemon. The API key is never read:
# the config only names the existing secrets directory.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
demo=$root/.demo
data=$demo/data
ws=$demo/workspace
JUNO_BIN=${JUNO_BIN:-$root/.testbin/juno}
JUNO_INIT=${JUNO_INIT:-$root/.testbin/juno-init}
JUNOCODE_BIN=${JUNOCODE_BIN:-$root/.testbin/junocode}
PORT=${PORT:-8787}
secrets=${XDG_CONFIG_HOME:-$HOME/.config}/junocode/secrets

for f in "$JUNO_BIN" "$JUNO_INIT" "$JUNOCODE_BIN"; do
	[ -x "$f" ] || { echo "demo: missing $f (set JUNO_BIN, JUNO_INIT, JUNOCODE_BIN)" >&2; exit 1; }
done
[ -f "$secrets/opencode" ] || echo "demo: warning: $secrets/opencode not found; the agent step will fail until it holds 'Bearer KEY'" >&2

mkdir -p "$data/projects" "$data/workflows" "$ws" "$data/owner/juno/config/junocode"
chmod 700 "$demo" "$data"

cat > "$data/owner/juno/config/junocode/config" <<CFG
provider = openai
base-url = https://opencode.ai/zen/go/v1
model = mimo-v2.6-flash
session-header = x-opencode-session
llm-secret = opencode
secrets-dir = $secrets
juno-bin = $JUNO_BIN
mem-fallback = rlimit
CFG

[ -f "$ws/test.sh" ] || cat > "$ws/test.sh" <<'T'
#!/bin/sh
# passes once hello.txt exists and says hello
grep -q hello hello.txt && echo "ok: hello.txt" || { echo "FAIL: hello.txt missing or wrong"; exit 1; }
T

cat > "$data/projects/demo.json" <<P
{"name":"demo","workspace":"$ws","agent":{"provider":"openai","tools":["write"],"approve":{"run":"allow","write":"ask","network":"ask","spawn":"allow"}}}
P

cat > "$data/workflows/demo.wf" <<'W'
name = demo
project = demo
description = agent writes hello.txt, a human approves, a cell runs the tests

[step work]
kind = agent
prompt = Create a file hello.txt in the workspace containing the word hello.

[step review]
kind = approval
after = work
message = Run the tests?

[step test]
after = review
run = sh test.sh
W

echo "building junoworks"
(cd "$root" && go build -o bin/ ./cmd/...)

export JUNO_BIN JUNO_INIT
exec "$root/bin/junoworks" serve --port "$PORT" --data "$data" --junocode-bin "$JUNOCODE_BIN"
