package platform

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

var (
	ErrNotLocalFile      = errors.New("the selection is not a local file; choose a file on this computer")
	ErrPortalUnavailable = errors.New("no XDG desktop portal answered; install xdg-desktop-portal with a desktop backend such as xdg-desktop-portal-gnome, then try again")
)

type DialogKind uint8

const (
	DialogOpenFiles DialogKind = iota + 1
	DialogChooseFolder
	DialogSaveFile
)

type FileFilter struct {
	Name       string
	Extensions []string
}

type DialogChoice struct {
	Label   string
	Options []string
	Default int
}

type DialogRequest struct {
	Kind          DialogKind
	Title         string
	Filters       []FileFilter
	SuggestedName string
	Choice        DialogChoice
}

type DialogResult struct {
	Cancelled bool
	Files     []string
	Choice    int
}

func (r DialogRequest) Check() error {
	switch {
	case r.Kind < DialogOpenFiles || r.Kind > DialogSaveFile:
		return errors.New("dialog: the kind is not open files, choose folder, or save file")
	case r.Title == "":
		return errors.New("dialog: name the action in the title")
	case r.Kind == DialogChooseFolder && len(r.Filters) > 0:
		return errors.New("dialog: a folder choice takes no file filters")
	case (r.Kind == DialogSaveFile) != (r.SuggestedName != ""):
		return errors.New("dialog: only a save dialog suggests a file name, and it always does")
	case strings.ContainsAny(r.SuggestedName, `/\`+"\x00"):
		return errors.New("dialog: the suggested name contains a path separator or NUL")
	}
	if err := checkFilters(r.Filters); err != nil {
		return err
	}
	return r.Choice.check(r.Kind)
}

func (c DialogChoice) check(kind DialogKind) error {
	if len(c.Options) > 0 && kind != DialogSaveFile {
		return errors.New("dialog: only a save dialog offers a choice")
	}
	if len(c.Options) == 0 {
		if c.Label != "" || c.Default != 0 {
			return errors.New("dialog: a choice without options takes no label or default")
		}
		return nil
	}
	if err := c.checkLabels(); err != nil {
		return err
	}
	_, err := c.Chosen(c.Default)
	return err
}

func (c DialogChoice) checkLabels() error {
	if c.Label == "" || strings.ContainsRune(c.Label, 0) {
		return errors.New("dialog: name the choice with a label that has no NUL")
	}
	for _, option := range c.Options {
		if option == "" || strings.ContainsRune(option, 0) {
			return errors.New("dialog: each choice option needs a label that has no NUL")
		}
	}
	return nil
}

func (c DialogChoice) Chosen(index int) (int, error) {
	if index < 0 || index >= max(len(c.Options), 1) {
		return 0, fmt.Errorf("dialog: choice %d is not one of the %d options", index, len(c.Options))
	}
	return index, nil
}

func checkFilters(filters []FileFilter) error {
	for _, f := range filters {
		if f.Name == "" || len(f.Extensions) == 0 {
			return errors.New("dialog: each filter needs a name and at least one extension")
		}
		for _, ext := range f.Extensions {
			if ext == "" || strings.ContainsAny(ext, `./\*`+"\x00") {
				return fmt.Errorf("dialog: extension %q must be a bare suffix such as png", ext)
			}
		}
	}
	return nil
}

func LocalFile(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil || !localAuthority(u) || !plainURL(u) || !unambiguousPath(u) {
		return "", ErrNotLocalFile
	}
	return localPath(u.Path)
}

func localAuthority(u *url.URL) bool {
	host := u.Host == "" || strings.EqualFold(u.Host, "localhost")
	return strings.EqualFold(u.Scheme, "file") && u.User == nil && host
}

func plainURL(u *url.URL) bool {
	return u.Opaque == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func unambiguousPath(u *url.URL) bool {
	escapedSlash := strings.Contains(strings.ToLower(u.EscapedPath()), "%2f")
	return strings.HasPrefix(u.Path, "/") && !escapedSlash && !strings.ContainsRune(u.Path, 0)
}

func ParseURIList(list string) ([]string, error) {
	var paths []string
	for line := range strings.Lines(list) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		path, err := LocalFile(line)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	if len(paths) == 0 {
		return nil, ErrNotLocalFile
	}
	return paths, nil
}
