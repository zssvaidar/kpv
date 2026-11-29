// Package manifests reports which dependency manifests a directory holds,
// the names of the dependencies each declares and which of those are
// recognized Kafka clients (#22), so #41 can tell a project's language from
// its manifests and #38-#40 share one list of recognized clients.
//
// It reads only: every look is a projectfs Lstat or Open on the directory it
// is handed, it starts no process and logs nothing. It reports names only,
// never a version, a URL or any other text of a file, because that is where a
// manifest's credentials sit.
package manifests

import (
	"io"
	"io/fs"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// Kind is which manifest a file is.
type Kind string

// The manifests looked for, in the order a report lists them.
const (
	Requirements Kind = "requirementsTxt"
	Pyproject    Kind = "pyprojectToml"
	PackageJSON  Kind = "packageJson"
	GoMod        Kind = "goMod"
)

// files is each kind's exact file name, in report order.
var files = []struct {
	name string
	kind Kind
}{
	{"requirements.txt", Requirements},
	{"pyproject.toml", Pyproject},
	{"package.json", PackageJSON},
	{"go.mod", GoMod},
}

// Outcome is what reading one manifest came to.
type Outcome string

const (
	// Parsed means the manifest was read; its entry lists its dependencies.
	Parsed Outcome = "parsed"
	// NotParsed is pyproject.toml's: detected, its dependencies are #117's.
	NotParsed Outcome = "notParsed"
	// Unparseable is a manifest whose text could not be read as its format,
	// or that is not UTF-8.
	Unparseable Outcome = "unparseable"
	// TooLarge is a manifest over MaxManifestSize, which is not read.
	TooLarge Outcome = "tooLarge"
	// NotRegularFile is a directory, a FIFO, a symbolic link (never followed)
	// or anything else that is not a regular file.
	NotRegularFile Outcome = "notRegularFile"
	// Unreadable is a manifest that could not be opened or read.
	Unreadable Outcome = "unreadable"
)

// FindingKind is a finding about the directory or one manifest's line.
type FindingKind string

const (
	// NoManifest is the directory holding none of the four.
	NoManifest FindingKind = "noManifest"
	// UnsupportedLine is a requirements.txt line that is an option, a URL or
	// a path: not followed and not reported.
	UnsupportedLine FindingKind = "unsupportedLine"
)

// Finding is one finding; Line is the 1-based line of an UnsupportedLine
// (the first line of a continued one), 0 otherwise.
type Finding struct {
	Kind FindingKind
	Line int
}

// The package.json sections whose names are read.
const (
	SectionDependencies    = "dependencies"
	SectionDevDependencies = "devDependencies"
)

// Dependency is one declared dependency, by name only.
type Dependency struct {
	// Name is the PEP 503 normalized name (requirements.txt), the key exactly
	// as written (package.json) or the module path (go.mod).
	Name string
	// Section is package.json's section, "" for the other kinds.
	Section string
	// Indirect is a go.mod require marked // indirect.
	Indirect bool
}

// Manifest is one manifest found in the directory.
type Manifest struct {
	// File is the file's name in the directory, never a path.
	File    string
	Kind    Kind
	Outcome Outcome
	// Dependencies, for Parsed only, in file order, each once.
	Dependencies []Dependency
	// Clients are the recognized Kafka clients among Dependencies, by the
	// table's name, in the order they are declared.
	Clients []string
	// Findings are requirements.txt's UnsupportedLine findings.
	Findings []Finding
}

// Report is what Detect found. It names no primary manifest: choosing is
// #41's.
type Report struct {
	// Manifests is one entry per manifest found, in the order of the kinds.
	Manifests []Manifest
	// Findings holds NoManifest when Manifests is empty.
	Findings []Finding
}

// MaxManifestSize is the largest manifest read, 1 MiB.
const MaxManifestSize = 1 << 20

// Detect reports the manifests directly in directory (never below it), a
// directory the caller reached through the guard, as internal/gittrack's
// Check is handed one. The error is the directory's own: it cannot be
// looked in (projectfs kinds). Every problem with a manifest is its entry's
// outcome instead.
func Detect(directory projectfs.Path) (Report, error) {
	info, err := directory.Stat()
	if err != nil {
		return Report{}, err
	}
	if !info.IsDir() {
		return Report{}, &projectfs.PathError{
			Op: "detect manifests", Path: directory.Real(), Root: directory.Root(),
			Kind: projectfs.KindNotDirectory, Message: "not a directory",
		}
	}
	report := Report{}
	for _, file := range files {
		manifest, found, err := read(directory, file.name, file.kind)
		if err != nil {
			return Report{}, err
		}
		if found {
			report.Manifests = append(report.Manifests, manifest)
		}
	}
	if len(report.Manifests) == 0 {
		report.Findings = []Finding{{Kind: NoManifest}}
	}
	return report, nil
}

// read is the entry for one file name; found is false when there is no
// entry by that name. An error is one the directory gives for any name.
func read(directory projectfs.Path, name string, kind Kind) (Manifest, bool, error) {
	manifest := Manifest{File: name, Kind: kind}
	path, err := directory.Join(name)
	if err != nil {
		return Manifest{}, false, err
	}
	info, err := path.Lstat()
	switch {
	case projectfs.IsNotFound(err):
		return Manifest{}, false, nil
	case err != nil:
		return Manifest{}, false, err
	}
	data, outcome := contents(path, info)
	if outcome != "" {
		manifest.Outcome = outcome
		return manifest, true, nil
	}
	if !utf8.Valid(data) {
		manifest.Outcome = Unparseable
		return manifest, true, nil
	}
	var dependencies []Dependency
	var findings []Finding
	ok := true
	switch kind {
	case Pyproject:
		manifest.Outcome = NotParsed
		return manifest, true, nil
	case Requirements:
		dependencies, findings = parseRequirements(string(data))
	case PackageJSON:
		dependencies, ok = parsePackageJSON(data)
	case GoMod:
		dependencies, ok = parseGoMod(string(data))
	}
	if !ok {
		manifest.Outcome = Unparseable
		return manifest, true, nil
	}
	manifest.Outcome = Parsed
	manifest.Dependencies = unique(dependencies)
	manifest.Findings = findings
	manifest.Clients = recognized(kind, manifest.Dependencies)
	return manifest, true, nil
}

// contents reads a regular file of at most MaxManifestSize; a non-empty
// outcome is why it was not read.
func contents(path projectfs.Path, info fs.FileInfo) ([]byte, Outcome) {
	if !info.Mode().IsRegular() {
		return nil, NotRegularFile
	}
	if info.Size() > MaxManifestSize {
		return nil, TooLarge
	}
	file, err := path.Open()
	if err != nil {
		return nil, Unreadable
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	switch {
	case err != nil:
		return nil, Unreadable
	case !opened.Mode().IsRegular():
		return nil, NotRegularFile
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxManifestSize+1))
	switch {
	case err != nil:
		return nil, Unreadable
	case len(data) > MaxManifestSize:
		return nil, TooLarge
	}
	return data, ""
}

// unique keeps the first of each dependency, a package.json name once per
// section.
func unique(dependencies []Dependency) []Dependency {
	seen := map[[2]string]bool{}
	out := []Dependency{}
	for _, dependency := range dependencies {
		key := [2]string{dependency.Section, dependency.Name}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, dependency)
	}
	return out
}
