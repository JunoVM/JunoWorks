# Workflow files

A workflow is a text file: top-level keys, then one `[step NAME]` section per
step. Lines are `key = value`; `#` starts a comment line. A key may appear
once per section, except `option` and `env`, which repeat.

## Top-level keys

| key | meaning |
| --- | --- |
| `name` | workflow name (letters, digits, `.` `_` `-`, up to 48) |
| `project` | the project whose workspace, policy and secrets the steps use |
| `description` | free text |

## Steps

`[step NAME]`: NAME is letters, digits, `_` `-`, up to 32 (it becomes part of
the juno cell name). At most 64 steps. `kind` selects the step kind and
defaults to `cell`. Steps start when everything listed in `after` has
succeeded; a failed dependency skips the step. Dependency cycles are errors.

### Common keys

| key | meaning |
| --- | --- |
| `kind` | `cell`, `approval`, `agent`, `snapshot` or `fork` |
| `after` | comma or space separated step names this step waits for |
| `variant` | label shown in the comparison view; cell, fork and agent steps only |

### kind = cell

Runs a command in a juno cell on the project workspace.

| key | meaning |
| --- | --- |
| `run` | the command, split like a minimal shell (quotes group, no expansion); required |
| `option` | a juno run option, repeatable; secrets must be declared by the project |
| `env` | `NAME=value`, repeatable |
| `timeout` | seconds, 0..86400, 0 means none |
| `artifacts` | globs relative to the workspace, collected after the step; no absolute paths, no `..`; symlinks are never followed |

### kind = approval

Waits for a human decision in the web UI or API. Takes only `after` and
`message` (the prompt shown). Approving continues the run; rejecting fails
the step.

### kind = agent

Opens a junocode session on the project workspace and gives it the task.

| key | meaning |
| --- | --- |
| `prompt` | the task text, required, up to 32 KiB; write `\n` for a line break |
| `timeout` | seconds, as for cells |

The session template (provider, tool labels, approval modes per tool class)
comes from the project. Tool requests that need a human show up as pending
approvals on the step. An agent step takes no `run`, `option`, `env` or
`artifacts`.

### kind = snapshot

Freezes the stopped cell of an earlier cell step.

| key | meaning |
| --- | --- |
| `of` | the cell step to snapshot; required, and also listed in `after` |
| `tag` | snapshot tag (default: the step name) |

The cell is kept until the run ends, then removed with its snapshots.

### kind = fork

Starts a new cell from a snapshot.

| key | meaning |
| --- | --- |
| `from` | the snapshot step; required, and also listed in `after` |
| `run`, `option`, `env`, `timeout`, `artifacts` | as for cell steps; the parent cell's preset, workspace and policy apply |

## Variants

Steps with the same shape but different `variant` labels are compared side by
side on the run's comparison page. Variant steps run in the same workspace,
so two variant steps may not collect the same `artifacts` path; give each its
own directory.

## Example

```
name = try-two-ways
project = demo

[step build]
run = make

[step snap]
kind = snapshot
of = build
after = build

[step fast]
kind = fork
from = snap
after = snap
variant = fast
run = ./try --fast
artifacts = out/fast/*

[step slow]
kind = fork
from = snap
after = snap
variant = slow
run = ./try --slow
artifacts = out/slow/*

[step ok]
kind = approval
after = fast, slow
message = Ship it?
```
