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

// projectSlot is the one template slot in the compose entries' argument
// lists. It must appear as a whole argument
// exactly once; substitute refuses any other shape rather than guess.
const projectSlot = "{project}"

// maxProjectLength caps a project name before the pattern is checked.
// #21's ProjectName answers at most 37 bytes; 64 leaves room for a
// Compose name of its own shape without letting an unbounded value reach
// an argument list. Builder-pinned (#32, deploy/CLAUDE.md).
const maxProjectLength = 64

// RunCompose runs name — DockerComposeUp, DockerComposeDown or
// DockerComposePs and no other table entry (DockerComposeLogs included:
// it belongs to RunComposeFollowing) — as
//
//	docker compose -f generated/compose.yaml -p <project> up -d --build
//	docker compose -f generated/compose.yaml -p <project> down
//	docker compose -f generated/compose.yaml -p <project> ps -a --format json
//
// from dir, with the table entry's timeout, stdout cap, retained stderr
// (MaxStderr) and dockerEnv passthrough. project must match
// ^[a-z0-9][a-z0-9_-]*$ and be at most maxProjectLength bytes; dir must be
// absolute, exist and be a directory. A refusal is KindInvalidArgument
// before anything starts. On failure the returned Output still holds what
// was captured (stdout is empty when the cap killed the run), and the
// error is the same *Error Run answers.
func RunCompose(ctx context.Context, name Name, project, dir string) (Output, error) {
	if name != DockerComposeUp && name != DockerComposeDown && name != DockerComposePs {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	args, err := composeArgs(name, project, dir)
	if err != nil {
		return Output{}, err
	}
	program, _ := Lookup(name)
	return execute(ctx, program, args, dir, nil, nil)
}

// composeArgs is the validation the compose entry points share: only the
// four compose entries, a project matching the pattern and a directory that
// is absolute, present and a directory, all refused as KindInvalidArgument
// before anything starts, and the template's one slot substituted. Each
// public entry point refuses the names it does not serve before calling
// this, so up, down and ps never run through RunComposeFollowing, ps never
// runs through RunComposeStreaming, and logs never runs through RunCompose
// or RunComposeStreaming. It answers the argument list only; the caller
// re-looks-up its entry, found whenever this answers nil error, so no
// Program is built here.
func composeArgs(name Name, project, dir string) ([]string, error) {
	if name != DockerComposeUp && name != DockerComposeDown && name != DockerComposePs && name != DockerComposeLogs {
		return nil, &Error{Kind: KindInvalidArgument}
	}
	program, found := Lookup(name)
	if !found {
		return nil, &Error{Kind: KindInvalidArgument}
	}
	if !validProject(project) || !validDir(dir) {
		return nil, &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	args, ok := substitute(program.args, project)
	if !ok {
		return nil, &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	return args, nil
}

// RunComposeStreaming is RunCompose with its output delivered linewise to
// sink as the child writes it (#32, slice 2): the up and down entries
// only (ps is captured, never streamed), the same project and directory
// validation inside this package, the same timeout, stdout cap (counted here, before any redaction the caller
// does), retained stderr in the returned Output, group kill and error
// kinds — only the delivery differs. Lines arrive without their newline,
// a partial final line is flushed at the end of the run, and a line longer
// than this package's internal bound is delivered truncated to that bound
// (the caller truncates again, shorter, for display). sink must not block
// and must be safe for concurrent use across the two streams (LineSink's
// contract). A nil sink is KindInvalidArgument before anything starts:
// streaming with nowhere to stream to is a caller mistake, not a run.
func RunComposeStreaming(ctx context.Context, name Name, project, dir string, sink LineSink) (Output, error) {
	if name != DockerComposeUp && name != DockerComposeDown {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	if sink == nil {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	args, err := composeArgs(name, project, dir)
	if err != nil {
		return Output{}, err
	}
	program, _ := Lookup(name)
	return execute(ctx, program, args, dir, nil, sink)
}

// RunComposeFollowing runs DockerComposeLogs — following the project's
// container logs — and delivers its output linewise to sink (#34). It is
// the logs entry's only entry point: the project and directory get the same
// validation as RunCompose, nothing else can be named, and sink must not be
// nil. The run is a follow-mode run over the shared execute core: stdout is
// delivered to sink and discarded rather than retained or capped (no
// outputTooLarge kill), stderr is kept as usual, and the run ends on exit,
// its 24-hour timeout or the context. Compose merges the containers'
// stdout and stderr onto its own stdout, so every delivered line is
// StreamStdout (probe in deploy/CLAUDE.md); lines arrive without newline and
// a partial final line is flushed at the end, as with RunComposeStreaming.
func RunComposeFollowing(ctx context.Context, project, dir string, sink LineSink) (Output, error) {
	if sink == nil {
		return Output{}, &Error{Kind: KindInvalidArgument}
	}
	args, err := composeArgs(DockerComposeLogs, project, dir)
	if err != nil {
		return Output{}, err
	}
	program, _ := Lookup(DockerComposeLogs)
	return execute(ctx, program, args, dir, nil, sink)
}

// networkSlot is the one template slot in DockerRemoveNetwork's argument
// list, filled only by RemoveProjectNetwork.
const networkSlot = "{network}"

// ProjectNetworkSuffix is what a project's bridge network is named after
// the project: internal/codegen/compose's templates/compose.yaml.tmpl
// names the docker-mode network {{.Project}}-net, and that is the name
// RemoveProjectNetwork removes. internal/deploy's network_docker_test.go
// holds the two together against a real daemon.
const ProjectNetworkSuffix = "-net"

// RemoveProjectNetwork runs DockerRemoveNetwork,
//
//	docker network rm -f <project>-net
//
// from "/", with the entry's timeout, stdout cap, retained stderr and
// dockerEnv passthrough (#45). It is that entry's only entry point. project
// is validated as composeArgs validates it, a refusal being
// KindInvalidArgument before anything starts, and the slot takes the
// project's network name and nothing else. Docker answers 0 when the
// network is not there or was removed, and refuses, removing nothing, while
// a container still uses it.
func RemoveProjectNetwork(ctx context.Context, project string) error {
	program, found := Lookup(DockerRemoveNetwork)
	if !found {
		return &Error{Kind: KindInvalidArgument}
	}
	if !validProject(project) {
		return &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	args := make([]string, len(program.args))
	slots := 0
	for i, arg := range program.args {
		if arg == networkSlot {
			slots++
			args[i] = project + ProjectNetworkSuffix
		} else {
			args[i] = arg
		}
	}
	if slots != 1 {
		return &Error{Kind: KindInvalidArgument, Program: program.executable}
	}
	_, err := execute(ctx, program, args, "/", nil, nil)
	return err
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
