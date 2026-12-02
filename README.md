<!-- Copyright 2026, Dario Casalinuovo.
     SPDX-License-Identifier: LGPL-2.1-or-later -->
# junoworks

A local web app for running workflows on top of [juno](https://github.com/JunoVM/JunoVM) and [junocode](https://github.com/JunoVM/junocode). A workflow is a text file of steps. Some steps run commands in isolated juno cells, some hand a prompt to a junocode agent, and some stop and wait for you to approve. You watch the run in a browser, with logs, the agent's transcript and the files it produced.

It listens on 127.0.0.1 only. Anything beyond that takes an explicit flag.

## What it does

- **Projects.** A project is a workspace directory plus an agent template: which approval modes the agent gets, and an optional juno policy.
- **Workflows.** A plain text file of steps with `after =` dependencies. Step kinds are `cell`, `agent`, `approval`, `snapshot` and `fork`. See `docs/workflows.md`.
- **Runs.** Independent steps run in parallel, up to `--parallel`. A failed step skips whatever depends on it. Each run page shows step state, cell logs, the live agent transcript with reasoning folded, pending approvals and artifacts.
- **People.** Admins edit projects and workflows, operators approve, reject and cancel, viewers read.
- **Steps work without an agent.** A workflow of cell steps needs juno and nothing else.

## Quick start

You need a juno build (`juno` and `juno-init`), `junocode`, and Go 1.24.

    make demo

This writes a throwaway project and workflow into `.demo/`, starts the server on 127.0.0.1:8787 and prints the login token. The full walk-through, including how to point it at a real model, is in `docs/quickstart.md`.

By hand:

    make build
    bin/junoworks serve --port 8787 --data ~/jw-data --junocode-bin /path/to/junocode
    bin/junoworks token
    bin/junoworks run WORKFLOW

The token also works as `Authorization: Bearer TOKEN` against the JSON API. The CLI talks to a unix socket and needs no token.

## Tests

    make test       unit tests against a mock junocode socket
    make test-it    real cells and a real junocode daemon with the mock provider

`make test-it` finds the binaries in `.testbin/`, or through `JUNO_BIN`, `JUNO_INIT` and `JUNOCODE_BIN`.

## Layout

| Path | What lives there |
|---|---|
| `cmd/junoworks` | the command line: `serve`, `run`, `token`, `user` |
| `internal/engine` | runs workflows: scheduling, cells, agent steps, snapshots, artifacts |
| `internal/junocode` | client for the junocode socket |
| `internal/supervisor` | starts and watches the junocode daemons |
| `internal/store` | files on disk for projects, workflows and runs |
| `internal/users` | accounts and roles |
| `internal/web` | the HTTP API, pages and templates |

## Docs

- `docs/quickstart.md`: first run, config, projects
- `docs/workflows.md`: the workflow file format

## Licence

LGPL-2.1-or-later. See `LICENSE`.
