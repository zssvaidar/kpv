package catalog

import (
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// Importable directories (#96, slice B): the directories under an authorized
// root that hold no pipeline.yaml, so they may be imported instead of opened
// as pipelines (#48). A directory holding one — of any kind, readable or not
// — is a listed pipeline, never imported, and a root that is itself a
// pipeline lists none of its subdirectories, exactly as the pipeline list
// does not look inside it. Only a directory proved to hold no pipeline.yaml
// is listed or pinned here: one that cannot be looked in is left out, never
// guessed at.
//
// Nothing about an importable directory is cached or watched, and listing or
// pinning one never changes the disk. What an import does with the directory
// — detection (#41), parsing (#37) and mapping (#42) — is
// internal/importer's; this package only finds and pins the directory, said
// once in CLAUDE.md with the decision that an imported model is kept nowhere.

// ImportableDirectory is one directory that may be imported: a Location whose
// Directory is "" for the root itself.
type ImportableDirectory struct {
	Location
}

// ImportableRoot is one stored project root and the importable directories
// in it.
type ImportableRoot struct {
	// Path is the real path of the root, as the roots store holds it.
	Path string
	// Available is true when the root was authorized and could be looked in
	// for the whole of this list. An unavailable root has a Reason and no
	// Directories, never the ones it had before.
	Available bool
	// Reason is why the root is unavailable, "" when it is available.
	Reason projectfs.ErrorKind
	// Truncated is true when the root holds more than projectfs.MaxListing
	// entries, so not every directory in it was looked at.
	Truncated bool
	// SkippedLinks is how many symbolic links directly inside the root were
	// not followed.
	SkippedLinks int
	// Directories are the importable directories: the root itself first
	// (Directory "") when it holds no pipeline.yaml, then each directory
	// directly inside it holding none, sorted by directory name, byte order.
	// Never nil.
	Directories []ImportableDirectory
}

// ImportableList is every stored root with its importable directories, in
// the roots store's order.
type ImportableList struct {
	Roots []ImportableRoot
}

// ListImportable is every stored root with the directories in it an import
// may start from, read from disk now.
//
// The roots are checked through Roots.List before the scan and again after
// it, as List checks them, and a root unavailable in either, or whose scan
// failed part-way, has its reason and no directories, never a partial list.
// A root that holds pipeline.yaml is itself a pipeline, so it has no
// importable directories at all and its subdirectories are not looked at.
// At most projectfs.MaxListing entries of a root are examined; more is
// Truncated.
//
// ListImportable never creates, changes or removes anything on disk.
func (c *Catalog) ListImportable() ImportableList {
	before := c.roots.List()
	scanned := make(map[string]importScan, len(before))
	for _, status := range before {
		if status.Available {
			scanned[status.Path] = c.scanImportableRoot(status.Path)
		} else {
			scanned[status.Path] = importScan{failed: rootReason(status.Reason)}
		}
	}
	after := c.roots.List()
	out := ImportableList{Roots: make([]ImportableRoot, 0, len(after))}
	for _, status := range after {
		root := ImportableRoot{Path: status.Path, Directories: []ImportableDirectory{}}
		if !status.Available {
			root.Reason = rootReason(status.Reason)
			out.Roots = append(out.Roots, root)
			continue
		}
		result, seen := scanned[status.Path]
		if !seen {
			result = c.scanImportableRoot(status.Path)
		}
		if result.failed != "" {
			root.Reason = result.failed
			out.Roots = append(out.Roots, root)
			continue
		}
		root.Available = true
		root.Truncated = result.truncated
		root.SkippedLinks = result.skippedLinks
		root.Directories = result.directories
		out.Roots = append(out.Roots, root)
	}
	c.logImportable(out)
	return out
}

func (c *Catalog) logImportable(list ImportableList) {
	var directories, unavailable, truncated, links int
	for _, root := range list.Roots {
		if !root.Available {
			unavailable++
		}
		if root.Truncated {
			truncated++
		}
		links += root.SkippedLinks
		directories += len(root.Directories)
	}
	c.logger.Debug("the importable directories were listed", "roots", len(list.Roots), "unavailable", unavailable,
		"truncated", truncated, "directories", directories, "skippedLinks", links)
}

// importScan is what one root's importable scan found.
type importScan struct {
	failed       projectfs.ErrorKind
	truncated    bool
	skippedLinks int
	directories  []ImportableDirectory
}

// holdsPipelineYAML reports whether dir — a pinned directory — holds a file
// named pipeline.yaml, whatever it is. A failure to describe the name other
// than its absence is the kind saying so: absence is never guessed from a
// failure the pin itself caused, which the caller maps.
func holdsPipelineYAML(dir projectfs.Path) (bool, projectfs.ErrorKind) {
	file, err := dir.Join(FileName)
	if err != nil {
		return false, projectfs.KindIO
	}
	_, err = file.Lstat()
	if err == nil {
		return true, ""
	}
	switch projectfs.KindOf(err) {
	case projectfs.KindNotFound, projectfs.KindNotDirectory:
		return false, ""
	case projectfs.KindForbidden:
		return false, projectfs.KindForbidden
	}
	return false, rootReason(projectfs.KindOf(err))
}

// scanImportableRoot lists the importable directories in one available root.
func (c *Catalog) scanImportableRoot(path string) importScan {
	pin, failed := c.pinRoot(path)
	if failed != "" {
		return importScan{failed: failed}
	}
	defer func() { _ = pin.Close() }()
	dir := pin.Path()

	// A root that holds pipeline.yaml is that one pipeline, and none of its
	// subdirectories is importable, as none is listed.
	holds, kind := holdsPipelineYAML(dir)
	if kind == projectfs.KindForbidden {
		return importScan{failed: rootReason(kind)}
	}
	if holds {
		return importScan{directories: []ImportableDirectory{}}
	}
	if kind != "" {
		return importScan{failed: kind}
	}

	names, truncated, links, failed := readNames(dir)
	if failed != "" {
		return importScan{failed: failed}
	}
	result := importScan{
		truncated:    truncated,
		skippedLinks: links,
		directories:  []ImportableDirectory{{Location: Location{Root: path}}},
	}
	for _, name := range names {
		importable, failed := c.importableIn(dir, name)
		if failed != "" {
			return importScan{failed: failed}
		}
		if importable {
			result.directories = append(result.directories, ImportableDirectory{Location: Location{Root: path, Directory: name}})
		}
	}
	return result
}

// importableIn reports whether the directory name in the pinned root dir
// holds no pipeline.yaml, pinning it to look. A directory that cannot be
// pinned or looked in — a link swapped in, one that cannot be searched — is
// not importable here: it was not proved to hold none. The root itself
// stopping working is the one failure answered, as scanDirectory answers it.
func (c *Catalog) importableIn(dir projectfs.Path, name string) (bool, projectfs.ErrorKind) {
	sub, err := dir.Join(name)
	if err != nil {
		return false, ""
	}
	pin, err := sub.Pin()
	if err != nil {
		if projectfs.KindOf(err) == projectfs.KindForbidden {
			return false, projectfs.KindForbidden
		}
		return false, ""
	}
	defer func() { _ = pin.Close() }()
	holds, kind := holdsPipelineYAML(pin.Path())
	if kind == projectfs.KindForbidden {
		return false, projectfs.KindForbidden
	}
	if kind != "" || holds {
		return false, ""
	}
	return true, ""
}

// ImportableDir is one importable directory, pinned. Its Path is what
// detection walks and what an imported file is read through; Close releases
// the pin and everything pinned under the directory stays refusal-backed
// once it does (projectfs).
type ImportableDir struct {
	path    projectfs.Path
	release func()
}

// Path is the pinned directory.
func (d *ImportableDir) Path() projectfs.Path { return d.path }

// Close releases the pin.
func (d *ImportableDir) Close() error {
	d.release()
	return nil
}

// PinImportable pins the importable directory at location, as Open pins a
// pipeline directory but inverted: only a directory the importable list
// could show is pinned. The root answers as Open answers it
// (KindNotAuthorized, KindRootUnavailable); a directory name that is not a
// single name is KindInvalid; a directory that is gone, is a link, starts
// with ".", or sits in a root that is itself a pipeline is KindNotFound
// (its pin's own kinds — link, changed, unreadable — as pinOne answers
// them, for the directory itself); and a directory holding pipeline.yaml,
// the root itself included, is KindRootIsPipeline, because it is opened as
// a pipeline and never imported. The root is asked about once more after
// the pin, so a root that went away meanwhile answers that rather than a
// directory read through it.
//
// Pinning changes nothing on disk.
func (c *Catalog) PinImportable(location Location) (*ImportableDir, error) {
	if !validLocation(location) {
		return nil, &Error{Kind: KindInvalid}
	}
	if fault := c.rootStatus(location.Root); fault != nil {
		return nil, fault
	}
	rootPin, failed := c.pinRoot(location.Root)
	if failed != "" {
		return nil, c.rootFault(location.Root, failed)
	}
	release := func() { _ = rootPin.Close() }
	dir := rootPin.Path()
	if location.Directory != "" {
		if len(location.Directory) > 0 && location.Directory[0] == '.' {
			release()
			return nil, &Error{Kind: KindNotFound}
		}
		// The list does not look inside a root that is itself a pipeline.
		if holds, _ := holdsPipelineYAML(dir); holds {
			release()
			return nil, &Error{Kind: KindNotFound}
		}
		pin, err := c.pinOne(location.Root, dir, location.Directory)
		if err != nil {
			release()
			return nil, err
		}
		releaseRoot := release
		release = func() { _ = pin.Close(); releaseRoot() }
		dir = pin.Path()
	}
	holds, kind := holdsPipelineYAML(dir)
	switch {
	case holds:
		release()
		return nil, &Error{Kind: KindRootIsPipeline}
	case kind == projectfs.KindForbidden:
		release()
		return nil, c.rootFault(location.Root, projectfs.KindForbidden)
	case kind != "":
		release()
		return nil, c.unlessRootGone(location.Root, KindUnreadable)
	}
	if fault := c.rootStatus(location.Root); fault != nil {
		release()
		return nil, fault
	}
	return &ImportableDir{path: dir, release: release}, nil
}

// pinImportableDirectory is PinImportable in the shape pinPipelineDirectory
// answers: the pinned directory and the function that releases every pin.
func (c *Catalog) pinImportableDirectory(location Location) (projectfs.Path, func(), error) {
	pinned, err := c.PinImportable(location)
	if err != nil {
		return projectfs.Path{}, func() {}, err
	}
	return pinned.Path(), func() { _ = pinned.Close() }, nil
}
