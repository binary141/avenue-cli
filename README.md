# avenue-cli

A command-line client for [Avenue](../avenue). It uses the Avenue Go SDK
(`../avenue/sdk`) for every API call.

## Build

Avenue is pulled in from the local checkout at `../avenue` (see the `replace`
in `go.mod`), so that checkout must sit next to this repo.

```sh
go build -o avenue-cli .
```

## Usage

```sh
# Sign in. The password is prompted for and never saved.
./avenue-cli login --server https://avenue.example.com --email you@example.com

# Upload one or more files to the root folder.
./avenue-cli upload report.pdf photo.jpg

# Sign out. This ends the session on the server and deletes the local copy.
./avenue-cli logout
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
