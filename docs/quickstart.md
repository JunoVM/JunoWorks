# Quickstart: send a prompt and watch it work in cells

junoworks is a local web app. It runs workflows on top of juno: command steps
run in isolated cells, agent steps drive a junocode session in the project
workspace, and approval steps wait for you.

## What you need

- `juno` and `juno-init` (a juno build), `junocode` (and optionally
  `juno-shell`), Go 1.24.
- For a real model: an OpenCode Go key in the junocode secrets directory (see
  below). Tests and the mock provider need no key.

The Makefile looks for the binaries in `.testbin/` (`juno`, `juno-init`,
`junocode`); override with `JUNO_BIN`, `JUNO_INIT`, `JUNOCODE_BIN`.

## One command

    make demo

`scripts/demo.sh` creates `.demo/` (git-ignored), writes the junocode config
for the OpenCode Go endpoint, a project `demo` with a small workspace, and the
workflow `demo` (agent, approval, cell that runs `sh test.sh`), then starts
junoworks on 127.0.0.1:8787 with a supervised junocode daemon. It prints the
URL and the login token. `PORT=9000 make demo` picks another port. The key is
never read or copied: the config only points `secrets-dir` at your existing
`${XDG_CONFIG_HOME:-$HOME/.config}/junocode/secrets` (the file `opencode`
holds `Bearer YOUR_KEY`).

Open the URL, paste the token on the login page, open the project `demo`, type
a prompt in the Prompt box and press Send. The run page shows the agent
transcript live; when the agent wants to write or run something an approval
appears: Approve or Reject. To run the whole example, open Workflows, `demo`,
Run: agent, then the approval step ("Run the tests?"), then the test cell with
its log.

## By hand

Start the server:

    go build -o bin/ ./cmd/...
    bin/junoworks serve --port 8787 --data ~/jw-data --junocode-bin /path/to/junocode

Flags of `serve`: `--port` (TCP port on 127.0.0.1, default 8787), `--listen
HOST:PORT` (only 127.0.0.1 unless `--insecure-remote`), `--data DIR` (default
`$XDG_DATA_HOME/junoworks`), `--junocode SOCKET` (use an already running
daemon), `--junocode-bin PATH` (start and supervise a daemon for you and one per
extra user), `--parallel N` (concurrent cell steps, default 4). Go flags accept
`-flag` and `--flag`.

The token is printed at start and kept in `$XDG_RUNTIME_DIR/junoworks/token`
(`bin/junoworks token` prints it). Log in at `/login`, or send it as
`Authorization: Bearer TOKEN` to the JSON API. The CLI (`bin/junoworks run
WORKFLOW [--no-wait]`) uses the unix socket and needs no token.

With `--junocode-bin`, the daemon's config is
`DATA/owner/juno/config/junocode/config` (extra users: `DATA/tenants/NAME/...`).
`juno` is found through `juno-bin` in that file, `$JUNO_BIN`, then `PATH`.

### junocode config for OpenCode Go

    provider = openai
    base-url = https://opencode.ai/zen/go/v1
    model = mimo-v2.6-flash
    session-header = x-opencode-session
    llm-secret = opencode
    secrets-dir = /home/YOU/.config/junocode/secrets
    juno-bin = /path/to/juno
    mem-fallback = rlimit

`llm-secret` names a file in `secrets-dir` containing the whole Authorization
value, `Bearer KEY`. Keep it mode 0600; the config never holds the key.
For a keyless trial use `provider = mock:/path/script.json` (see the junocode
README).

## Create a project

Projects page, fill in:

- Name and Workspace directory (an absolute path; leave it empty and
  `~/junoworks/NAME` is created; agents and cells work there).
- Agent template, needed for agent steps: provider label (informational),
  tool labels, and approval modes, one `class=mode` per line, e.g.
  `write=allow-workspace`. Classes not listed ask a human.
- Optional: juno policy file, secret names, default juno options.

API: `POST /api/projects` with the same fields as JSON.

## A workflow with a cell, an agent and an approval

Workflows, New workflow (format: `docs/workflows.md`):

    name = fix-and-test
    project = demo
    description = build, let the agent fix it, ask me, test again

    [step build]
    run = sh test.sh
    timeout = 60

    [step fix]
    kind = agent
    after = build
    prompt = The tests fail. Make hello.txt contain the word hello.

    [step review]
    kind = approval
    after = fix
    message = Looks right? Run the tests again.

    [step verify]
    after = review
    run = sh test.sh
    artifacts = hello.txt

A failed `build` skips `fix`; use the one-step Prompt box when you only want
the agent. The run page shows each step's state, logs, the agent transcript
(reasoning folded), pending approvals and artifacts. Operators can approve,
reject and cancel; viewers read only; admins edit projects and workflows.

Run it from the workflow page (Run), from the CLI (`bin/junoworks run
fix-and-test`) or `POST /api/workflows/fix-and-test/run`. A project prompt over
the API: `POST /api/projects/demo/prompt` with `{"prompt":"..."}`.

## Tests

    make test       # unit tests, mock junocode socket
    make test-it    # real juno cells and a real junocode daemon (mock provider)
