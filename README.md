# p5

A keyboard-driven Linux terminal app for Perforce, written in Go. Inspect a working diff, move the file into a pending changelist, review the other files in that change, and submit it from one session.

## Run locally

From this checkout, with Go 1.23.12 or newer installed:

```sh
go build -o p5 .
./p5 --demo
```

The dashboard uses green for additions, amber for edits, and red for deletions. If your shell sets `NO_COLOR`, run `./p5 --demo --color` to enable the palette for that session.

Demo mode has two sample workspaces. Edits, moves and submissions update the in-memory session. Restart the demo to reset it.

For live work, put the Perforce `p4` client on your PATH and configure your usual server, user, workspace and login. From your workspace, run the built binary or install it with `go install .` and run `p5`. The dashboard shows the active client in its header.

## Update p5

Run `p5 update` to install the latest stable GitHub release for Linux amd64 or arm64. Releases ship the binary as a `.tar.gz` archive so the execute bit survives the download; `p5 update` fetches the archive and installs the `p5` binary inside it (raw binaries from older releases are still accepted). Use `./p5 update` for a binary in the current directory. The command replaces the executable you invoked, so its containing directory must be writable. It preserves symlinks and skips the download when the installed version is already current or newer. A `dev` build can update directly to a release. Run `p5 --version` to see the installed version.

## Review and submit a change

1. Open **Local** with `2` to see changes that Perforce can reconcile. Press Enter to preview a file. Press `o` and confirm to open it.
2. Open **Opened** with `1`. Press Space to mark files, then `c` to create a changelist with those files, or `m` to pick an existing destination. With no marks, the action uses the highlighted file. Marks survive filtering and clear on refresh or a view change.
3. Open **Pending** with `3`. Press `e` to replace a numbered changelist's description. Press Enter on a changelist to review its files. Enter on a file opens its diff. Use `b` for side-by-side layout, `w` for whitespace handling and Esc to go back.
4. From the changelist's file list, press `s` to submit the entire change. The confirmation shows its file count, including files outside the current filter. For the default changelist, p5 also prompts for a description.
5. Open **History** with `4` and press Enter on the submission to see its description, affected files and available diffs.

`p5 ws` opens the workspace selector. Press Enter or Space to save the highlighted workspace as your Perforce default with `p4 set P4CLIENT=<name>`. An exported `P4CLIENT` or directory-specific `P4CONFIG` can override that default. Filter by name, root, host or description with `/`. Use `p5 ws -u alice` (also `--user alice`) to list another user’s clients, or `p5 ws --no-tui` for a table with roots, hosts and last access dates.

The dashboard’s **Workspaces** tab (`5`) lists clients owned by the configured user. Enter selects a client for the current p5 session. Each subsequent live request uses that client. Your shell keeps its existing P4CLIENT setting.

## Navigation

| Key | Action |
| --- | --- |
| Tab / Shift+Tab, 1–5 | Switch views |
| ↑ / ↓, k / j | Move the cursor or scroll detail |
| PgUp / PgDn, Ctrl+B / Ctrl+F | Move one page |
| / | Filter the current list. Enter keeps the filter, Esc clears it |
| Space / a | Mark one file or toggle all visible files |
| l | Read the highlighted file's revision history |
| x | Revert marked or highlighted opened files after typing `revert` |
| r | Reload the current view |
| ? | Open keyboard help |
| Esc / q | Go back or quit |

## Command entry points

```sh
p5                       # opened files in the active workspace
p5 local                 # preview unopened changes across the workspace
p5 change                # pending changelists
p5 submit -c 12345        # open that changelist for review
p5 changes -m 50         # latest 50 submitted changes in the client view
p5 ws --plain            # print workspace rows for a script
```

The dashboard commands support `--demo` (also `--dummy-data`) and `--plain` (also `--no-tui`). Piped output automatically uses plain mode. In plain mode, each tab-separated row contains the kind, label, group and note displayed by the view. Working-file labels are workspace-relative when Perforce returns a mapped client path.

The following direct commands invoke the live p4 CLI and stream its output. They accept native file specifications and options. Delete and revert ask for confirmation unless passed `-y`.

```sh
p5 add docs/guide.md
p5 edit -c 12345 src/main.go
p5 diff src/main.go
p5 filelog src/main.go
p5 delete obsolete.txt
p5 revert -a src/main.go
p5 sync -n               # preview a recursive sync from this directory
```

## Development

To prepare a release, check out its version tag and run `make release`. Attach both `dist/p5_linux_amd64.tar.gz` and `dist/p5_linux_arm64.tar.gz` to the GitHub release — do not attach raw binaries, as a browser download of a raw binary loses the execute bit. Each tarball contains a single `p5` binary. The build embeds the checked-out tag. To specify it explicitly, use a command such as `make release VERSION=v1.2.3` and publish under the same tag.

```sh
go test -race ./...
go vet ./...
```

With `p4` and `p4d` on PATH, run the live integration test:

```sh
P5_INTEGRATION=1 go test -count=1 -run TestPerforceWorkflow -v
```

The test creates a temporary server database and workspace, connects over a local pipe and exercises reconcile, move, edit, submit, history and revert. The design draws on [p4-belle](https://github.com/DemonGiggle/p4-belle).
