package catalog

import (
	"errors"
	"io"
	"io/fs"
	"sort"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// Listing a pipeline directory's files (#91): ListSourceFiles lists one
// directory inside a listed pipeline's directory, so #15's file tree can show
// only paths the agent listed. It is the listing beside ReadSource and
// WriteSource (source.go), and shares their path rules, their pinning and
// their root answers. Nothing is read from any file in the directory: an
// entry is described by its name in the pinned directory and never opened,
// so a FIFO among them cannot block the listing.
//
// An entry whose name starts with "." is not listed, so .env and .gitignore
// are never offered; SourceListing.HiddenCount says how many of the examined
// entries were left out that way. At most projectfs.MaxListing entries are
// examined; more is Truncated, never an error.

// SourceEntryKind is what one listed entry is, without following it.
type SourceEntryKind string

const (
	// SourceEntryFile is a regular file; its entry carries its size.
	SourceEntryFile SourceEntryKind = "file"
	// SourceEntryDirectory is a directory.
	SourceEntryDirectory SourceEntryKind = "directory"
	// SourceEntryLink is a symbolic link, whatever it points at. It is
	// listed and never followed.
	SourceEntryLink SourceEntryKind = "link"
	// SourceEntryOther is a named pipe, a socket or a device.
	SourceEntryOther SourceEntryKind = "other"
)

// SourceFileEntry is one entry of a listed directory.
type SourceFileEntry struct {
	// Name is the entry's name in the listed directory.
	Name string
	// Kind is what the entry is, without following it.
	Kind SourceEntryKind
	// Size is the file's size in bytes, set exactly when Kind is
	// SourceEntryFile.
	Size int64
	// HasSize reports whether Size is set.
	HasSize bool
	// Generated is true when the entry is generated itself or under
	// generated/, the first segment compared ignoring letter case.
	Generated bool
	// Reserved is true when the entry is pipeline.yaml or kpv-messages.json
	// at the top of the pipeline directory, compared ignoring letter case.
	Reserved bool
}

// SourceListing is what one directory inside a pipeline directory holds.
type SourceListing struct {
	Location
	// Path is the directory listed, relative to the pipeline directory,
	// "" for the pipeline directory itself.
	Path string
	// Entries are what the directory holds, sorted by name in byte order.
	// Never nil.
	Entries []SourceFileEntry
	// HiddenCount is how many of the examined entries were left out
	// because their name starts with ".".
	HiddenCount int
	// Truncated is true when the directory holds more than the
	// projectfs.MaxListing entries examined.
	Truncated bool
}

// ListSourceFiles lists the directory at path in the pipeline at location,
// path "" for the pipeline directory itself (#91).
//
// A location that is not a single directory name, or a path sourceSegments
// refuses (an empty, "." or ".." segment, one starting with ".", a backslash,
// a NUL, a trailing "/"), is KindInvalid and nothing is touched. The
// pipeline directory is found as ReadSource finds it, and it and every
// directory on path are pinned one name at a time: a link anywhere on path
// is KindLink, a swap KindChanged, an unsearchable directory KindUnreadable,
// a missing directory KindNotFound, and something on path that is not a
// directory KindNotDirectory. The listed directory is read through its pin
// by single names, at most projectfs.MaxListing entries examined.
func (c *Catalog) ListSourceFiles(location Location, path string) (*SourceListing, error) {
	var segments []string
	if path != "" {
		var ok bool
		segments, ok = sourceSegments(path)
		if !ok {
			return nil, &Error{Kind: KindInvalid}
		}
	}
	if !validLocation(location) {
		return nil, &Error{Kind: KindInvalid}
	}
	dir, release, err := c.pinPipelineDirectory(location)
	if err != nil {
		return nil, err
	}
	defer release()

	current := dir
	var pins []*projectfs.PinnedDir
	releasePins := func() {
		for index := len(pins) - 1; index >= 0; index-- {
			_ = pins[index].Close()
		}
	}
	defer releasePins()
	for _, name := range segments {
		next, err := current.Join(name)
		if err != nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if info, err := next.Lstat(); err == nil {
			if info.Mode()&fs.ModeSymlink == 0 && !info.IsDir() {
				return nil, c.unlessRootGone(location.Root, KindNotDirectory)
			}
		} else if projectfs.KindOf(err) == projectfs.KindNotFound || projectfs.KindOf(err) == projectfs.KindNotDirectory {
			return nil, c.unlessRootGone(location.Root, KindNotFound)
		}
		pin, err := c.pinOne(location.Root, current, name)
		if err != nil {
			return nil, err
		}
		pins = append(pins, pin)
		current = pin.Path()
	}

	listing, err := c.readSourceDirectory(location.Root, current, segments)
	if err == nil {
		err = c.rootStatusError(location.Root)
	}
	if err != nil {
		return nil, err
	}
	listing.Location = location
	listing.Path = path
	return listing, nil
}

// readSourceDirectory reads the pinned directory dir, at most
// projectfs.MaxListing entries examined, and answers what it holds. An entry
// is described by its single name in dir (Lstat, never opened) the way the
// directory browsers describe one; one that vanishes between the reading
// and the describing is left out, as there is nothing left to show.
func (c *Catalog) readSourceDirectory(root string, dir projectfs.Path, segments []string) (*SourceListing, error) {
	underGenerated := len(segments) > 0 && isGenerated(segments)
	opened, err := dir.Open()
	if err != nil {
		switch projectfs.KindOf(err) {
		case projectfs.KindForbidden:
			return nil, c.rootFault(root, projectfs.KindForbidden)
		case projectfs.KindNotFound, projectfs.KindNotDirectory:
			return nil, c.unlessRootGone(root, KindNotFound)
		case projectfs.KindUnreadable:
			return nil, c.unlessRootGone(root, KindUnreadable)
		}
		if errors.Is(err, fs.ErrPermission) {
			return nil, c.unlessRootGone(root, KindUnreadable)
		}
		return nil, c.unlessRootGone(root, KindIO)
	}
	defer func() { _ = opened.Close() }()
	raw, err := opened.ReadDir(projectfs.MaxListing + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		if errors.Is(err, fs.ErrPermission) {
			return nil, c.unlessRootGone(root, KindUnreadable)
		}
		return nil, c.unlessRootGone(root, KindIO)
	}
	listing := &SourceListing{Entries: []SourceFileEntry{}, Truncated: len(raw) > projectfs.MaxListing}
	if listing.Truncated {
		raw = raw[:projectfs.MaxListing]
	}
	for _, entry := range raw {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			listing.HiddenCount++
			continue
		}
		child, err := dir.Join(name)
		if err != nil {
			continue
		}
		info, err := child.Lstat()
		switch {
		case err != nil && (projectfs.KindOf(err) == projectfs.KindNotFound || projectfs.KindOf(err) == projectfs.KindNotDirectory):
			continue
		case err != nil && projectfs.KindOf(err) == projectfs.KindForbidden:
			return nil, c.rootFault(root, projectfs.KindForbidden)
		case err != nil:
			return nil, c.unlessRootGone(root, KindUnreadable)
		}
		listed := SourceFileEntry{
			Name:      name,
			Generated: underGenerated || (len(segments) == 0 && strings.EqualFold(name, generatedDirectory)),
			Reserved:  len(segments) == 0 && (strings.EqualFold(name, FileName) || strings.EqualFold(name, MessagesFileName)),
		}
		switch mode := info.Mode(); {
		case mode&fs.ModeSymlink != 0:
			listed.Kind = SourceEntryLink
		case mode.IsDir():
			listed.Kind = SourceEntryDirectory
		case mode.IsRegular():
			listed.Kind = SourceEntryFile
			listed.Size = info.Size()
			listed.HasSize = true
		default:
			listed.Kind = SourceEntryOther
		}
		listing.Entries = append(listing.Entries, listed)
	}
	sort.Slice(listing.Entries, func(i, j int) bool {
		return listing.Entries[i].Name < listing.Entries[j].Name
	})
	return listing, nil
}
