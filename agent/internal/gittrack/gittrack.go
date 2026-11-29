// Package gittrack tells whether git tracks a pipeline's root .env (#73), by
// reading the repository's index file in process through the path guard. It
// never runs git: no request may start a process (internal/process), and
// what git would commit is what its index holds.
//
// It looks for a .git directory in the pipeline directory and in the
// authorized root that holds it, reading both when both exist (#115), and
// nowhere above: the guard forbids
// reading outside the roots, so a repository above the root answers
// NoRepository. A .git that is a file (a worktree's or submodule's gitdir:
// line) or a link is never followed.
package gittrack

import (
	"context"
	"io"
	"io/fs"
	"log/slog"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// State is the answer for one pipeline's .env.
type State string

const (
	// Tracked means the index holds the pipeline's .env (any stage, intent-to-add
	// included), compared ignoring ASCII case.
	Tracked State = "tracked"
	// NotTracked means a repository was found and its index does not hold it, or
	// it has no index yet.
	NotTracked State = "notTracked"
	// NoRepository means no .git in the pipeline directory or its root.
	NoRepository State = "noRepository"
	// CannotTell means something was found that could not be read; Reason says
	// what.
	CannotTell State = "cannotTell"
)

// Reason is why the answer is CannotTell. It is a kind only, never a path or
// a byte of a file.
type Reason string

// The reasons, as pipelines.schema.json's envTrackingReason describes each.
const (
	ReasonGitFile            Reason = "gitFile"
	ReasonGitLink            Reason = "gitLink"
	ReasonGitUnreadable      Reason = "gitUnreadable"
	ReasonIndexLink          Reason = "indexLink"
	ReasonIndexNotRegular    Reason = "indexNotRegular"
	ReasonIndexUnreadable    Reason = "indexUnreadable"
	ReasonTooLarge           Reason = "tooLarge"
	ReasonUnsupportedVersion Reason = "unsupportedVersion"
	ReasonSplitIndex         Reason = "splitIndex"
	ReasonSparseIndex        Reason = "sparseIndex"
	ReasonUnknownExtension   Reason = "unknownExtension"
	ReasonChecksumMismatch   Reason = "checksumMismatch"
	ReasonCorrupt            Reason = "corrupt"
)

// Reasons is every reason, in a fixed order.
var Reasons = []Reason{
	ReasonGitFile, ReasonGitLink, ReasonGitUnreadable, ReasonIndexLink, ReasonIndexNotRegular,
	ReasonIndexUnreadable, ReasonTooLarge, ReasonUnsupportedVersion, ReasonSplitIndex,
	ReasonSparseIndex, ReasonUnknownExtension, ReasonChecksumMismatch, ReasonCorrupt,
}

// Answer is the state and, for CannotTell only, its reason.
type Answer struct {
	State  State
	Reason Reason
}

// MaxIndexSize is the largest index read, 64 MiB. A larger one is
// CannotTell with ReasonTooLarge and is not read.
const MaxIndexSize = 64 << 20

// envFile is the file the check is about, at the pipeline root.
const envFile = ".env"

// Checker answers the question and logs a CannotTell by its reason.
type Checker struct {
	logger *slog.Logger
}

// New returns a Checker logging to logger; nil discards.
func New(logger *slog.Logger) *Checker {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Checker{logger: logger}
}

// Check answers whether git tracks the .env at the root of pipeline, a
// directory the caller reached through the guard (a pin's Path, as
// internal/catalog's open and create hold). root is the authorized root
// holding it and directory the pipeline's single name in root, or "" when
// the root is itself the pipeline (then root is not looked at again).
func (c *Checker) Check(pipeline, root projectfs.Path, directory string) Answer {
	answer := c.check(pipeline, root, directory)
	if answer.State == CannotTell {
		c.logger.LogAttrs(context.Background(), slog.LevelWarn,
			"gittrack: could not tell whether git tracks .env", slog.String("reason", string(answer.Reason)))
	}
	return answer
}

func (c *Checker) check(pipeline, root projectfs.Path, directory string) Answer {
	nearest, nearestFound := look(pipeline, envFile)
	if directory == "" {
		if nearestFound {
			return nearest
		}
		return Answer{State: NoRepository}
	}
	// Both repositories are read (#115): a pipeline's own .git does not stop
	// the root's repository from committing <directory>/.env, so the nearest
	// does not win alone.
	outer, outerFound := look(root, directory+"/"+envFile)
	return combine(nearest, nearestFound, outer, outerFound)
}

// combine is the answer for two repositories, the nearest first: Tracked if
// either tracks the file, else CannotTell if either could not be read (the
// nearest's reason first), else NotTracked if either was found.
func combine(nearest Answer, nearestFound bool, outer Answer, outerFound bool) Answer {
	switch {
	case !nearestFound && !outerFound:
		return Answer{State: NoRepository}
	case !outerFound:
		return nearest
	case !nearestFound:
		return outer
	case nearest.State == Tracked || outer.State == Tracked:
		return Answer{State: Tracked}
	case nearest.State == CannotTell:
		return nearest
	case outer.State == CannotTell:
		return outer
	}
	return Answer{State: NotTracked}
}

func cannotTell(reason Reason) Answer { return Answer{State: CannotTell, Reason: reason} }

// look is the answer for the repository whose .git is in directory, for the
// path want inside it; found is false when directory has no .git.
func look(directory projectfs.Path, want string) (Answer, bool) {
	dotGit, err := directory.Join(".git")
	if err != nil {
		return cannotTell(ReasonGitUnreadable), true
	}
	info, err := dotGit.Lstat()
	switch {
	case projectfs.IsNotFound(err):
		return Answer{}, false
	case err != nil:
		return cannotTell(ReasonGitUnreadable), true
	case info.Mode()&fs.ModeSymlink != 0:
		return cannotTell(ReasonGitLink), true
	case info.Mode().IsRegular():
		return cannotTell(ReasonGitFile), true
	case !info.IsDir():
		return cannotTell(ReasonGitUnreadable), true
	}
	pinned, err := dotGit.Pin()
	if err != nil {
		return cannotTell(ReasonGitUnreadable), true
	}
	defer func() { _ = pinned.Close() }()
	return readIndexIn(pinned.Path(), want), true
}

// readIndexIn reads the index in the pinned .git directory.
func readIndexIn(gitDir projectfs.Path, want string) Answer {
	index, err := gitDir.Join("index")
	if err != nil {
		return cannotTell(ReasonIndexUnreadable)
	}
	info, err := index.Lstat()
	switch {
	case projectfs.IsNotFound(err):
		// As a fresh git init: nothing has been added.
		return Answer{State: NotTracked}
	case err != nil:
		return cannotTell(ReasonIndexUnreadable)
	case info.Mode()&fs.ModeSymlink != 0:
		return cannotTell(ReasonIndexLink)
	case !info.Mode().IsRegular():
		return cannotTell(ReasonIndexNotRegular)
	case info.Size() > MaxIndexSize:
		return cannotTell(ReasonTooLarge)
	}
	file, err := index.Open()
	if err != nil {
		return cannotTell(ReasonIndexUnreadable)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		return cannotTell(ReasonIndexNotRegular)
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxIndexSize+1))
	if err != nil {
		return cannotTell(ReasonIndexUnreadable)
	}
	if len(data) > MaxIndexSize {
		return cannotTell(ReasonTooLarge)
	}
	result := readIndex(data, want)
	switch {
	case result.reason != "":
		return cannotTell(result.reason)
	case result.tracked:
		return Answer{State: Tracked}
	}
	return Answer{State: NotTracked}
}
