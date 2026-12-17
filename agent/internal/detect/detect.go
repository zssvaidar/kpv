// Package detect reports, before anything is parsed, which supported
// languages a project directory holds and a ranked list of the source files
// worth parsing as its entry point, each with its language and the reasons it
// is on the list (#41). #96 serves the report and lets the user pick one; this
// package never picks.
//
// It reads only: the manifests come from internal/manifests, read once, and
// every other look is a projectfs Pin, ReadDir, Lstat or Open on the directory
// it is handed. It starts no process and logs nothing. A candidate is found by
// a text match on its imports, not a parse: it is only a file worth parsing.
package detect

import (
	"errors"
	"io"
	"io/fs"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/manifests"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// Language is a supported language.
type Language string

// The supported languages, in the order a report lists them. TypeScript
// covers the JavaScript files its parser (#39) reads too.
const (
	Python     Language = "python"
	TypeScript Language = "typescript"
	Go         Language = "go"
)

var languages = []Language{Python, TypeScript, Go}

// extensions maps a source file's extension to its language. Others (.cjs,
// .tsx, .jsx) are #123's.
var extensions = map[string]Language{
	".py":  Python,
	".ts":  TypeScript,
	".mts": TypeScript,
	".js":  TypeScript,
	".mjs": TypeScript,
	".go":  Go,
}

// manifestLanguages is the language each manifest kind counts as.
var manifestLanguages = map[manifests.Kind]Language{
	manifests.Requirements: Python,
	manifests.Pyproject:    Python,
	manifests.PackageJSON:  TypeScript,
	manifests.GoMod:        Go,
}

// entryPointNames are the conventional entry-point file names, which rank
// first.
var entryPointNames = map[string]bool{
	"main.py":     true,
	"__main__.py": true,
	"app.py":      true,
	"main.ts":     true,
	"index.ts":    true,
	"main.js":     true,
	"index.js":    true,
	"main.go":     true,
}

// excludedDirectories are never walked into, below the directory detected
// in, besides every name starting with ".".
var excludedDirectories = map[string]bool{
	".git":         true,
	"node_modules": true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
}

// excluded reports whether a directory by this name is skipped.
func excluded(name string) bool {
	return excludedDirectories[name] || strings.HasPrefix(name, ".")
}

// MaxEntries is the most directory entries the walk looks at, every name a
// directory lists counting once (an excluded directory and a link included,
// nothing inside an excluded directory). Past it the walk stops and the
// report says so.
const MaxEntries = 10000

// MaxSourceSize is the largest source file read, 1 MiB, the same as
// catalog.MaxFileSize. A larger one is not read and is not a candidate.
const MaxSourceSize = 1 << 20

// The reasons a candidate carries, fixed sentences, in the order they are
// listed on it. The import reason is its marker's and a manifest's is
// manifestReason's.
const (
	ReasonEntryPointName = "its name is a conventional entry point"
	ReasonTopLevel       = "it is in the directory itself, not a subdirectory"
)

// manifestReason is the reason a manifest declaring a recognized client gives
// that client's language's candidates, for example "requirements.txt
// declares confluent-kafka".
func manifestReason(file, client string) string { return file + " declares " + client }

// Outcome is what the detection came to.
type Outcome string

const (
	// Found is one candidate or more.
	Found Outcome = "found"
	// NoCandidate is supported source files and none of them a candidate.
	// No low-confidence guess is made.
	NoCandidate Outcome = "noCandidate"
	// NoSupportedLanguage is no source file of a supported language. It is
	// never mapped to the nearest supported one.
	NoSupportedLanguage Outcome = "noSupportedLanguage"
)

// WarningKind is why an entry was skipped.
type WarningKind string

const (
	// Unreadable is a file or directory this process cannot open or read.
	Unreadable WarningKind = "unreadable"
	// Changed is an entry that changed while it was being looked at: a
	// directory or file swapped for something else between the look and the
	// open.
	Changed WarningKind = "changed"
	// TooLarge is a source file over MaxSourceSize, not read.
	TooLarge WarningKind = "tooLarge"
	// NotText is a source file that is not UTF-8 or holds a NUL byte.
	NotText WarningKind = "notText"
)

// Warning is one entry skipped; the rest of the tree is still walked.
type Warning struct {
	// Path is relative to the directory, with / separators.
	Path string
	Kind WarningKind
}

// LanguageFound is one supported language the directory holds.
type LanguageFound struct {
	Language Language
	// Manifests are the file names of the manifests of this language in the
	// directory itself, in manifests' order.
	Manifests []string
	// SourceFiles is how many source files of this language the walk saw,
	// read or not.
	SourceFiles int
}

// Candidate is one source file worth parsing as the entry point.
type Candidate struct {
	// Path is relative to the directory, with / separators.
	Path     string
	Language Language
	// Reasons are every reason that applied, as fixed sentences.
	Reasons []string
}

// Report is what Detect found. No candidate is chosen: the order is a
// ranking, and the user picks (#96).
type Report struct {
	// Languages are every supported language found, by a manifest or a
	// source file, in the order of the languages.
	Languages []LanguageFound
	// Candidates, ranked: a conventional entry-point name first, then fewer
	// directories deep, then path order.
	Candidates []Candidate
	// Outcome is Found, NoCandidate or NoSupportedLanguage.
	Outcome Outcome
	// Stopped is the walk stopping at MaxEntries; what it had not reached is
	// not in the report.
	Stopped bool
	// Warnings are the entries skipped, in walk order.
	Warnings []Warning
	// Manifests is internal/manifests' report on the directory, as it was
	// used.
	Manifests manifests.Report
}

// Detect reports the languages and candidates in directory, a directory the
// caller reached through the guard and pinned, as manifests.Detect is handed
// one. The error is the directory's own (it cannot be looked in, or it stops
// being authorized during the walk); every problem with an entry below it is
// a warning instead.
func Detect(directory projectfs.Path) (Report, error) {
	return detect(directory, MaxEntries)
}

// detect is Detect with the entry limit given, so a test can reach it.
func detect(directory projectfs.Path, limit int) (Report, error) {
	manifestReport, err := manifests.Detect(directory)
	if err != nil {
		return Report{}, err
	}
	w := &walker{top: directory, limit: limit, sources: map[Language]int{}}
	if err := w.walk(nil); err != nil {
		return Report{}, err
	}
	report := Report{
		Stopped:   w.stopped,
		Warnings:  w.warnings,
		Manifests: manifestReport,
	}

	found := map[Language][]string{}
	reasons := map[Language][]string{}
	for _, manifest := range manifestReport.Manifests {
		language := manifestLanguages[manifest.Kind]
		found[language] = append(found[language], manifest.File)
		for _, client := range manifest.Clients {
			reasons[language] = append(reasons[language], manifestReason(manifest.File, client))
		}
	}
	sourceFiles := 0
	for _, language := range languages {
		sourceFiles += w.sources[language]
		if len(found[language]) > 0 || w.sources[language] > 0 {
			report.Languages = append(report.Languages, LanguageFound{
				Language: language, Manifests: found[language], SourceFiles: w.sources[language],
			})
		}
	}

	rank(w.candidates)
	for _, file := range w.candidates {
		candidate := Candidate{Path: file.path, Language: file.language}
		if file.entryPoint {
			candidate.Reasons = append(candidate.Reasons, ReasonEntryPointName)
		}
		if file.depth == 0 {
			candidate.Reasons = append(candidate.Reasons, ReasonTopLevel)
		}
		candidate.Reasons = append(candidate.Reasons, file.imports...)
		candidate.Reasons = append(candidate.Reasons, reasons[file.language]...)
		report.Candidates = append(report.Candidates, candidate)
	}
	switch {
	case len(report.Candidates) > 0:
		report.Outcome = Found
	case sourceFiles > 0:
		report.Outcome = NoCandidate
	default:
		report.Outcome = NoSupportedLanguage
	}
	return report, nil
}

// found is one candidate as the walk saw it, before ranking.
type found struct {
	path       string
	language   Language
	depth      int
	entryPoint bool
	imports    []string
}

// walker walks the tree below top, depth first in name order, holding one
// directory descriptor at a time.
type walker struct {
	top        projectfs.Path
	limit      int
	seen       int
	stopped    bool
	sources    map[Language]int
	candidates []found
	warnings   []Warning
}

// walk lists the directory at the names below top and handles each entry;
// subdirectories are walked after the directory's own files, with its pin
// closed. The error is top's own.
func (w *walker) walk(names []string) error {
	directory := w.top
	if len(names) > 0 {
		joined, err := w.top.Join(names...)
		if err != nil {
			return w.skip(names, err)
		}
		pin, err := joined.Pin()
		if err != nil {
			if projectfs.KindOf(err) == projectfs.KindChanged {
				// A directory that opens but cannot be searched is refused
				// changed too; it is still a directory, not a swap.
				if info, lstatErr := joined.Lstat(); lstatErr == nil && info.IsDir() {
					w.warn(names, Unreadable)
					return nil
				}
			}
			return w.skip(names, err)
		}
		defer func() { _ = pin.Close() }()
		directory = pin.Path()
	}
	entries, err := directory.ReadDir()
	if err != nil {
		if len(names) == 0 {
			return err
		}
		return w.skip(names, err)
	}
	var subdirectories []string
	for _, entry := range entries {
		if w.seen >= w.limit {
			w.stopped = true
			break
		}
		w.seen++
		name := entry.Name()
		path, err := directory.Join(name)
		if err != nil {
			continue
		}
		at := append(append([]string(nil), names...), name)
		info, err := path.Lstat()
		if err != nil {
			if err := w.skip(at, err); err != nil {
				return err
			}
			continue
		}
		switch {
		case info.IsDir():
			if !excluded(name) {
				subdirectories = append(subdirectories, name)
			}
		case info.Mode().IsRegular():
			if err := w.file(path, at, info); err != nil {
				return err
			}
		}
		// A symbolic link, a FIFO, a device or a socket is never followed or
		// opened.
	}
	for _, name := range subdirectories {
		if w.stopped {
			break
		}
		if err := w.walk(append(append([]string(nil), names...), name)); err != nil {
			return err
		}
	}
	return nil
}

// file handles one regular file seen by Lstat.
func (w *walker) file(path projectfs.Path, at []string, info fs.FileInfo) error {
	name := at[len(at)-1]
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return nil
	}
	language, ok := extensions[name[dot:]]
	if !ok {
		return nil
	}
	w.sources[language]++
	// A Go file Go's build rules exclude by name is still a Go source
	// file the walk saw, but is never read and never a candidate.
	if language == Go && goBuildExcluded(name) {
		return nil
	}
	if info.Size() > MaxSourceSize {
		w.warn(at, TooLarge)
		return nil
	}
	text, kind, err := w.read(path, info)
	if err != nil {
		return err
	}
	if kind != "" {
		w.warn(at, kind)
		return nil
	}
	var imports []string
	for _, client := range manifests.Clients() {
		marker := markers[client.Name]
		if marker.language == language && marker.imports(text) {
			imports = append(imports, marker.reason)
		}
	}
	if len(imports) == 0 {
		return nil
	}
	w.candidates = append(w.candidates, found{
		path: strings.Join(at, "/"), language: language, depth: len(at) - 1,
		entryPoint: entryPointNames[name], imports: imports,
	})
	return nil
}

// read opens a file Lstat saw as regular and reads it, refusing one that is
// no longer what was seen (a regular file of the same size and modification
// time). A non-empty kind is why it was not read.
func (w *walker) read(path projectfs.Path, seen fs.FileInfo) (string, WarningKind, error) {
	file, err := path.Open()
	if err != nil {
		if w.gone(err) {
			return "", "", err
		}
		return "", kindOf(err), nil
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	switch {
	case err != nil:
		return "", Unreadable, nil
	case !opened.Mode().IsRegular() || opened.Size() != seen.Size() || !opened.ModTime().Equal(seen.ModTime()):
		return "", Changed, nil
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxSourceSize+1))
	switch {
	case err != nil:
		return "", Unreadable, nil
	case len(data) > MaxSourceSize:
		return "", TooLarge, nil
	case !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0:
		return "", NotText, nil
	}
	return string(data), "", nil
}

// skip records an entry that could not be looked at as a warning, or returns
// the error when it is top's own. An entry gone by the time it is looked at
// is skipped with no warning.
func (w *walker) skip(at []string, err error) error {
	if w.gone(err) {
		return err
	}
	if projectfs.IsNotFound(err) {
		return nil
	}
	w.warn(at, kindOf(err))
	return nil
}

// gone reports whether err is the directory itself no longer being
// authorized (revoked, or its pin closed), which ends the detection. A
// forbidden refusal of one entry, a link swapped in leading out of the
// directory, is not.
func (w *walker) gone(err error) bool {
	if !projectfs.IsForbidden(err) {
		return false
	}
	_, statErr := w.top.Stat()
	return projectfs.IsForbidden(statErr)
}

// kindOf is the warning for an entry's error.
func kindOf(err error) WarningKind {
	var pathErr *projectfs.PathError
	if errors.As(err, &pathErr) && (pathErr.Kind == projectfs.KindChanged || pathErr.Kind == projectfs.KindForbidden) {
		return Changed
	}
	return Unreadable
}

func (w *walker) warn(at []string, kind WarningKind) {
	w.warnings = append(w.warnings, Warning{Path: strings.Join(at, "/"), Kind: kind})
}

// rank orders candidates by the documented rules, so the same tree always
// gives the same order.
func rank(candidates []found) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.entryPoint != b.entryPoint {
			return a.entryPoint
		}
		if a.depth != b.depth {
			return a.depth < b.depth
		}
		return a.path < b.path
	})
}
