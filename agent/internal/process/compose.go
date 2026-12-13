package process

import (
	"context"
	"os"
	"path/filepath"
)

// The one bounded extension of the fixed table (#32): deploy's compose
// runs. Their argument lists are templates with a single {project} slot,
// and this file is the only place that slot may be filled. The caller
// supplies a table name, the project value and a working directory —
// nothing else: no flag, no executable, no environment value and no other
// argument can reach the child, and stdin is empty. RunCompose validates
// the project and the directory here, inside process, before anything
// starts, substitutes the one slot, and then runs exactly as Run does
// (execute in process.go: group kill on ctx end, caps, kinds), in the
// validated directory instead of "/". Unlike Run it answers the captured
// stdout and retained stderr on failure too, so deploy can report the
// bounded output of a failed build; Run's own answers are unchanged.

// projectSlot is the one template slot in DockerComposeUp's and
// DockerComposeDown's argument lists. It must appear as a whole argument
// exactly once; substitute refuses any other shape rather than guess.
const projectSlot = "{project}"

// maxProjectLength caps a project name before the pattern is checked.
// #21's ProjectName answers at most 37 bytes; 64 leaves room for a
// Compose name of its own shape without letting an unbounded value reach
// an argument list. Builder-pinned (#32, deploy/CLAUDE.md).
const maxProjectLength = 64

// RunCompose runs name — DockerComposeUp or DockerComposeDown and no
// other table entry — as
//
//	docker compose -f generated/compose.yaml -p <project> up -d --build
//	docker compose -f generated/compose.yaml -p <project> down
//
// from dir, with the table entry's timeout, stdout cap, retained stderr
// (MaxStderr) and dockerEnv passthrough. project must match
// ^[a-z0-9][a-z0-9_-]*$ and be at most maxProjectLength bytes; dir must be
// absolute, exist and be a directory. A refusal is KindInvalidArgument
// before anything starts. On failure the returned Output still holds what
// was captured (stdout is empty when the cap killed the run), and the
// error is the same *Error Run answers.
func RunCompose(ctx context.Context, name Name, project, dir string) (Output, error) {
	if name != DockerComposeUp && name != DockerComposeDown {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	program, found := Lookup(name)
	if !found {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	if !validProject(project) || !validDir(dir) {
		return Output{}, &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	args, ok := substitute(program.args, project)
	if !ok {
		return Output{}, &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	return execute(ctx, program, args, dir, nil)
}

// validProject is ^[a-z0-9][a-z0-9_-]*$ with the length cap, written out
// so no pattern engine decides what reaches an argument. The first byte
// rule is what refuses a leading dash (a flag-shaped value) and every
// separator a path would need.
func validProject(project string) bool {
	if len(project) == 0 || len(project) > maxProjectLength {
		return false
	}
	for i := 0; i < len(project); i++ {
		c := project[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case i > 0 && (c == '_' || c == '-'):
		default:
			return false
		}
	}
	return true
}

// validDir is the working-directory rule: absolute, present, a directory.
// It is this package's one os.Stat (boundary allowlist in
// internal/projectfs/boundary_test.go, with the reason there).
func validDir(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

// substitute replaces the template's one {project} argument with project.
// A template with no slot, or more than one, is refused: the entry point
// may fill the slot the table declares, never invent one.
func substitute(template []string, project string) ([]string, bool) {
	args := make([]string, len(template))
	slots := 0
	for i, arg := range template {
		if arg == projectSlot {
			slots++
			args[i] = project
		} else {
			args[i] = arg
		}
	}
	if slots != 1 {
		return nil, false
	}
	return args, true
}
