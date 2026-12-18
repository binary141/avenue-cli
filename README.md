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

# Upload one or more files. On a terminal, pick the folder from a browser.
avenue-cli upload report.pdf photo.jpg

# Upload into a folder by path, e.g. Photos/2026.
avenue-cli upload --folder Photos/2026 scan.pdf

# Download by browsing folders on a terminal. Enter a number to open a folder or
# download a file, ".." to go up, "." to download the current folder as a zip,
# and "q" to cancel.
avenue-cli download

# Or download one file by its path. It is saved under its own name in the current
# directory, or to the path given with -o.
avenue-cli download Photos/2026/scan.pdf
avenue-cli download Photos/2026/scan.pdf -o ~/Downloads/scan.pdf

# Download a folder and all its subfolders as one zip, named after the folder
# (here 2026.zip). A trailing / names a folder, so Photos/2026/ is always a folder.
avenue-cli download Photos/2026/

# Sign out. This ends the session on the server and clears the local session.
# Settings are kept.
avenue-cli logout

# Save downloads without --output to a directory. It must exist. Unset, or an
# empty value, means the current directory.
avenue-cli config set download-dir ~/Downloads
avenue-cli config get download-dir
avenue-cli config set download-dir ""
```

`login` saves the server URL, the email, and a session token to the config file.
Its location follows the OS: `~/.config/avenue-cli/config.json` on Linux (or
under `$XDG_CONFIG_HOME`), `~/Library/Application Support/avenue-cli/config.json`
on macOS, and `%AppData%\avenue-cli\config.json` on Windows. On Linux and macOS
the file is created with mode `0600`. Windows doesn't use that mode, so the file
is protected by the permissions of your user profile. The password is never
written to disk.

On a terminal, `upload` and `download` show the percentage of each transfer on
stderr. Output that isn't a terminal, such as a pipe, has no progress lines.

If the session expires or is revoked, `upload` and `download` stop and ask you to
run `login` again.

If the local file already exists, `download` saves under a numbered name instead,
such as `scan (1).pdf`. Pass `--no-rename` to fail instead, or `--force` to replace
the existing file.

A download is written to a hidden `.name.part` file beside its destination and
renamed into place only after its size and checksum match the server's. Ctrl+C
removes the partial file. If a crash leaves one behind, `download` refuses to
start until you delete it. Downloads don't resume yet.

## Test

```sh
go test ./...
```

The tests run against a fake server, so they need no running Avenue instance.
