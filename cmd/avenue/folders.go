package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/binary141/avenue/sdk"
)

// errUploadCancelled is returned when the user backs out of the folder browser.
var errUploadCancelled = errors.New("upload cancelled")

// folderPrompt is shown under the folder list. Enter is the default answer, so
// it says what Enter does.
const folderPrompt = "Press Enter to upload here, or type a folder number: "

// folderRef is a folder the user is in. The root folder has an empty ID.
type folderRef struct {
	ID   string
	Name string
}

// listItems returns the items of folderID, an empty ID being the root folder.
// itemType is sdk.FolderItemTypeFolder or sdk.FolderItemTypeFile to list only
// one kind, or "" for both. Folders come first, each group in name order. The
// server pages its listing, so this keeps requesting pages until it has read
// the total the server reports.
func listItems(c *sdk.Client, h http.Header, folderID, itemType string) ([]sdk.FolderItem, error) {
	var items []sdk.FolderItem
	for page := 1; ; page++ {
		resp, err := c.ListFolderContents(h, folderID, sdk.ListOptions{
			Page:   page,
			Sort:   sdk.SortAsc,
			SortBy: sdk.SortByName,
			Type:   itemType,
		})
		if err != nil {
			return nil, fmt.Errorf("unable to list folder contents: %w", err)
		}
		items = append(items, resp.Items...)
		// Stop when the page size is unknown, a page came back empty, or the
		// pages so far cover the total. The empty-page check keeps a server
		// that reports a wrong total from looping forever.
		if resp.Limit <= 0 || len(resp.Items) == 0 || page*resp.Limit >= resp.Total {
			break
		}
	}
	slices.SortStableFunc(items, func(a, b sdk.FolderItem) int {
		return cmp.Compare(folderRank(a), folderRank(b))
	})
	return items, nil
}

// folderRank sorts folders before files.
func folderRank(item sdk.FolderItem) int {
	if item.Type == sdk.FolderItemTypeFolder {
		return 0
	}
	return 1
}

// resolveFolderPath returns the UUID of the folder at path, a slash-separated
// list of folder names from the root such as "Photos/2026". An empty path is
// the root folder and returns "".
func resolveFolderPath(c *sdk.Client, h http.Header, path string) (string, error) {
	folderID := ""
	var walked []string
	for _, name := range strings.Split(path, "/") {
		if name == "" {
			continue
		}
		folders, err := listItems(c, h, folderID, sdk.FolderItemTypeFolder)
		if err != nil {
			return "", err
		}

		var matches []sdk.FolderItem
		for _, f := range folders {
			if f.Name == name {
				matches = append(matches, f)
			}
		}
		parent := "/" + strings.Join(walked, "/")
		switch len(matches) {
		case 0:
			return "", fmt.Errorf("no folder named '%s' in '%s'", name, parent)
		case 1:
			folderID = matches[0].UUID
		default:
			return "", fmt.Errorf("%d folders named '%s' in '%s'; choose one by running upload without --folder", len(matches), name, parent)
		}
		walked = append(walked, name)
	}
	return folderID, nil
}

// browseFolder lets the user walk down from the root and choose the folder to
// upload into. It returns the chosen folder's UUID, or "" for the root folder.
func browseFolder(c *sdk.Client, h http.Header, p prompter) (string, error) {
	trail := []folderRef{{}} // starts at the root; the last entry is the current folder
	for {
		here := trail[len(trail)-1]
		folders, err := listItems(c, h, here.ID, sdk.FolderItemTypeFolder)
		if err != nil {
			return "", err
		}
		printFolderMenu(p.out, trail, folders)

		answer, err := p.line(folderPrompt)
		if err != nil {
			return "", err
		}
		switch answer {
		case "", ".":
			return here.ID, nil
		case "..":
			if len(trail) > 1 {
				trail = trail[:len(trail)-1]
			}
			continue
		case "q":
			return "", errUploadCancelled
		}

		n, err := strconv.Atoi(answer)
		if err != nil || n < 1 || n > len(folders) {
			_, _ = fmt.Fprintln(p.out, "enter a number from the list, '.', '..' or 'q'")
			continue
		}
		f := folders[n-1]
		trail = append(trail, folderRef{ID: f.UUID, Name: f.Name})
	}
}

// printFolderMenu shows the current path and its numbered subfolders.
func printFolderMenu(w io.Writer, trail []folderRef, folders []sdk.FolderItem) {
	names := make([]string, 0, len(trail))
	for _, f := range trail[1:] {
		names = append(names, f.Name)
	}
	_, _ = fmt.Fprintf(w, "\nUpload into /%s\n", strings.Join(names, "/"))
	if len(folders) == 0 {
		_, _ = fmt.Fprintln(w, "  (no subfolders)")
	}
	for i, f := range folders {
		_, _ = fmt.Fprintf(w, "  %d. %s\n", i+1, f.Name)
	}
	_, _ = fmt.Fprintln(w, "Type '..' to go up or 'q' to cancel.")
}

// chooseFolder returns the UUID of the folder to upload into. --folder wins.
// Otherwise a terminal gets the interactive browser, and anything else (a
// script or piped input) gets the root folder, which is "".
func chooseFolder(cmd *cobra.Command, c *sdk.Client, h http.Header, folderPath string) (string, error) {
	if folderPath != "" {
		return resolveFolderPath(c, h, folderPath)
	}
	if terminalFile(cmd.InOrStdin()) == nil {
		return "", nil
	}
	return browseFolder(c, h, newPrompter(cmd.InOrStdin(), cmd.ErrOrStderr()))
}
