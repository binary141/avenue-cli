package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/binary141/avenue/sdk"
)

// errDownloadCancelled is returned when the user backs out of the file browser.
var errDownloadCancelled = errors.New("download cancelled")

// downloadPrompt is shown under the item list. Unlike the upload browser, Enter
// doesn't pick anything, because a download needs a choice to be made.
const downloadPrompt = "Type a number to open a folder or download a file: "

// browseDownload lets the user walk the folder tree and choose what to download.
// A number opens a folder or chooses a file. '.' chooses the current folder as a
// zip archive, except at the root, which has no archive. '..' goes up, and 'q'
// cancels. It returns the chosen download.
func browseDownload(c *sdk.Client, h http.Header, p prompter) (transfer, error) {
	trail := []folderRef{{}} // starts at the root; the last entry is the current folder
	for {
		here := trail[len(trail)-1]
		items, err := listItems(c, h, here.ID, "")
		if err != nil {
			return transfer{}, err
		}
		printDownloadMenu(p.out, trail, items)

		answer, err := p.line(downloadPrompt)
		if err != nil {
			return transfer{}, err
		}
		switch answer {
		case "..":
			if len(trail) > 1 {
				trail = trail[:len(trail)-1]
			}
			continue
		case "q":
			return transfer{}, errDownloadCancelled
		case ".":
			if len(trail) == 1 {
				_, _ = fmt.Fprintln(p.out, "the root folder can't be downloaded; open a folder first")
				continue
			}
			return folderZipTransfer(c, h, here.ID, here.Name+".zip"), nil
		}

		n, err := strconv.Atoi(answer)
		if err != nil || n < 1 || n > len(items) {
			_, _ = fmt.Fprintln(p.out, "enter a number from the list, '..', '.' or 'q'")
			continue
		}
		item := items[n-1]
		if item.Type == sdk.FolderItemTypeFolder {
			trail = append(trail, folderRef{ID: item.UUID, Name: item.Name})
			continue
		}
		return fileTransfer(c, h, sdk.File{UUID: item.UUID, Name: item.Name, FileSize: item.FileSize, Checksum: item.Checksum}), nil
	}
}

// printDownloadMenu shows the current path and its numbered items. Folders end
// in "/" and files show their size.
func printDownloadMenu(w io.Writer, trail []folderRef, items []sdk.FolderItem) {
	names := make([]string, 0, len(trail))
	for _, f := range trail[1:] {
		names = append(names, f.Name)
	}
	_, _ = fmt.Fprintf(w, "\nBrowsing /%s\n", strings.Join(names, "/"))
	if len(items) == 0 {
		_, _ = fmt.Fprintln(w, "  (empty)")
	}
	for i, item := range items {
		if item.Type == sdk.FolderItemTypeFolder {
			_, _ = fmt.Fprintf(w, "  %2d. %s/\n", i+1, item.Name)
			continue
		}
		_, _ = fmt.Fprintf(w, "  %2d. %s  (%s)\n", i+1, item.Name, formatSize(item.FileSize))
	}
	if len(trail) == 1 {
		_, _ = fmt.Fprintln(w, "Type '..' to go up or 'q' to cancel.")
		return
	}
	_, _ = fmt.Fprintln(w, "Type '..' to go up, '.' to download this folder as a zip, or 'q' to cancel.")
}

// formatSize renders a byte count in the largest unit that keeps it under 1024.
func formatSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
