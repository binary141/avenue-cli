# avenue-cli

A command-line client for [Avenue](https://github.com/binary141/avenue) file
storage. It uploads files to the root folder of your account.

## Install

Requires the Go version in `go.mod` (1.27.4 or newer).

```sh
go install github.com/binary141/avenue-cli@latest
```

This puts `avenue-cli` in `$(go env GOBIN)`, or in `$(go env GOPATH)/bin` when
`GOBIN` is unset. Make sure that directory is on your `PATH`.

To build from a clone instead:

```sh
git clone https://github.com/binary141/avenue-cli.git
cd avenue-cli
go build -o avenue-cli .
```

## Usage

```sh
# Sign in. Anything not given as a flag is prompted for, and the password is
# typed without echo and never saved.
avenue-cli login

# Or pass the values as flags. A server URL without a scheme uses https.
avenue-cli login --server avenue.example.com --email you@example.com

# For a server that only speaks http, add --http.
avenue-cli login --server localhost:8080 --http

# Upload one or more files to the root folder.
avenue-cli upload report.pdf photo.jpg

# Sign out. This ends the session on the server and deletes the local copy.
avenue-cli logout
```

`login` saves the server URL, the email, and a session token to
`$XDG_CONFIG_HOME/avenue-cli/config.json` (`~/.config/avenue-cli/config.json`
by default). The file is created with mode `0600`. The password is never
written to disk.

If the session expires or is revoked, `upload` stops and asks you to run
`login` again.

## Test

```sh
go test ./...
```

The tests run against a fake server, so they need no running Avenue instance.
