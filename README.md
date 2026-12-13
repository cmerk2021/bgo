# bgo

Run and manage background tasks (`bg` + `go`). Linux only.

Each task runs in its own PTY under a small detached supervisor process, so it
survives your shell, keeps logging, and can be attached to later.

![A GIF showing bgo's usage](./bgo-demo.gif)

## Install

    go install github.com/cmerk2021/bgo@latest

Or from a checkout: `go install .` / `go build -o bgo .`

Requires Go and Linux.

## Usage

    bgo spawn <name> <command...>   start a task (fails if the name exists)
    bgo ls                          NAME, STATUS, PID, STARTED
    bgo logs <name>                 print the full log
    bgo logs -f <name>              print the log, then follow (Ctrl+C to stop)
    bgo attach <name>               attach to the task's PTY; Ctrl+] detaches
    bgo stop <name>                 SIGTERM to the process group, SIGKILL after ~5s
    bgo kill <name>                 SIGKILL the process group
    bgo rm <name>                   delete an exited task so the name can be reused

STATUS is `running`, `exited (<code>)`, or `signaled (<signal>)`.

Example:

    bgo spawn web python3 -m http.server
    bgo logs -f web
    bgo attach web
    bgo stop web && bgo rm web

## Storage

`$XDG_STATE_HOME/bgo/<name>/` (default `~/.local/state/bgo/<name>/`):
`state.json`, `output.log` (raw PTY output, including ANSI codes), and `sock`
(the attach socket; one client at a time).

## Test

    go test ./...

## Releases

Pushing a tag like `v0.1.0` triggers GitHub Actions to run GoReleaser, which
publishes linux/amd64 and linux/arm64 binaries (plus checksums) to the GitHub
release. To try a build locally: `goreleaser release --snapshot --clean`.
