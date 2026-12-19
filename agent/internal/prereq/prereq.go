// Package prereq tells, in process, whether the toolchains a deploy needs are
// present: Docker and its daemon, Compose v2, python3 and node (#51). Its one
// check runs the four probes of internal/process's program table on every
// call, with nothing cached, and reports each as a kind from a fixed set with
// a fixed sentence. No byte a probe writes, and no value from the
// environment, reaches the report: only the kind does. The package logs
// nothing.
//
// It is detection only. It never installs, upgrades or changes a toolchain,
// and it is the one place the agent asks: deploy (#32), the connectivity
// probe (#25), replay (#29), status (#35) and pre-deploy validation (#36)
// call Check rather than running docker their own way. No route serves the
// report yet (#111).
package prereq

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/zssvaidar/kpv/agent/internal/process"
)

// Tool names one entry of the report.
type Tool string

// The four tools, in the order the report lists them.
const (
	Docker  Tool = "docker"
	Compose Tool = "compose"
	Python3 Tool = "python3"
	Node    Tool = "node"
)

// tools is every tool the report has an entry for, in its order.
var tools = [...]Tool{Docker, Compose, Python3, Node}

// Kind is what a probe found. The set is fixed; which kinds a tool can have
// is kinds below.
type Kind string

// Every Kind an entry can have.
const (
	KindAvailable         Kind = "available"
	KindNotInstalled      Kind = "notInstalled"
	KindDaemonUnreachable Kind = "daemonUnreachable"
	KindPermissionDenied  Kind = "permissionDenied"
	KindMissing           Kind = "missing"
	KindTimedOut          Kind = "timedOut"
	KindUnsupported       Kind = "unsupported"
	KindFailed            Kind = "failed"
)

// sentences is the one fixed sentence of every kind each tool can have. No
// value is ever put into one.
var sentences = map[Tool]map[Kind]string{
	Docker: {
		KindAvailable:         "Docker is installed and its daemon is answering.",
		KindNotInstalled:      "Docker is not installed.",
		KindDaemonUnreachable: "Docker is installed but its daemon is not answering.",
		KindPermissionDenied:  "This user may not use Docker's socket.",
		KindTimedOut:          "Docker did not answer in time.",
		KindUnsupported:       "Checking Docker is not supported on this system.",
		KindFailed:            "Docker could not be checked.",
	},
	Compose: {
		KindAvailable:    "Compose v2 is available.",
		KindMissing:      "Docker is installed but Compose v2 is not available.",
		KindNotInstalled: "Compose is not installed, because Docker is not installed.",
		KindTimedOut:     "Compose did not answer in time.",
		KindUnsupported:  "Checking Compose is not supported on this system.",
		KindFailed:       "Compose could not be checked.",
	},
	Python3: {
		KindAvailable:    "python3 is installed.",
		KindNotInstalled: "python3 is not installed.",
		KindTimedOut:     "python3 did not answer in time.",
		KindUnsupported:  "Checking python3 is not supported on this system.",
		KindFailed:       "python3 could not be checked.",
	},
	Node: {
		KindAvailable:    "node is installed.",
		KindNotInstalled: "node is not installed.",
		KindTimedOut:     "node did not answer in time.",
		KindUnsupported:  "Checking node is not supported on this system.",
		KindFailed:       "node could not be checked.",
	},
}

// Entry is one tool's finding.
type Entry struct {
	Tool     Tool
	Kind     Kind
	Sentence string
}

// Report is every tool's entry: Docker, Compose, python3, node.
type Report struct {
	Entries []Entry
}

// Entry answers tool's entry, and false if the report has none.
func (r Report) Entry(tool Tool) (Entry, bool) {
	for _, entry := range r.Entries {
		if entry.Tool == tool {
			return entry, true
		}
	}
	return Entry{}, false
}

func entry(tool Tool, kind Kind) Entry {
	return Entry{Tool: tool, Kind: kind, Sentence: sentences[tool][kind]}
}

// Check runs every probe now and reports what each found. Docker and then
// Compose run one after the other, beside python3 and node; Compose is not
// run when there is no docker on PATH. Each probe is bounded by its own
// timeout in the program table, and a ctx that ends makes every probe not yet
// finished timedOut. Check is safe to call concurrently.
func Check(ctx context.Context) Report {
	found := make([]Entry, len(tools))
	var wait sync.WaitGroup
	wait.Add(3)
	go func() {
		defer wait.Done()
		docker := classify(Docker, probe(ctx, process.DockerInfo))
		found[0] = entry(Docker, docker)
		if docker == KindNotInstalled {
			found[1] = entry(Compose, KindNotInstalled)
			return
		}
		found[1] = entry(Compose, classify(Compose, probe(ctx, process.DockerComposeVersion)))
	}()
	go func() {
		defer wait.Done()
		found[2] = entry(Python3, classify(Python3, probe(ctx, process.Python3Version)))
	}()
	go func() {
		defer wait.Done()
		found[3] = entry(Node, classify(Node, probe(ctx, process.NodeVersion)))
	}()
	wait.Wait()
	return Report{Entries: found}
}

// probe runs one entry of the program table and keeps only its error; the
// stdout is never looked at.
func probe(ctx context.Context, name process.Name) error {
	program, known := process.Lookup(name)
	if !known {
		return &process.Error{Kind: process.KindInvalidProgram}
	}
	_, err := process.Run(ctx, program, nil)
	return err
}

// The recorded stderr of Docker's failures, lower-cased. Older CLIs say the
// first of each pair, Docker 28 and later the second.
var (
	daemonUnreachable = []string{
		"cannot connect to the docker daemon",
		"failed to connect to the docker api",
	}
	permissionDenied = []string{
		"permission denied while trying to connect to the docker daemon socket",
		"permission denied while trying to connect to the docker api",
	}
	composeMissing = []string{
		"'compose' is not a docker command",
		"unknown command: docker compose",
	}
)

// DockerFailure maps one Docker CLI failure — a probe's, or another
// bounded Docker entry's such as #35's compose ps — to the finding it
// indicates for Docker. A nil error is KindAvailable. Recognized daemon
// and permission messages map to those kinds; anything else that exited
// is failed, as classify decides for the Docker probe.
func DockerFailure(err error) Kind {
	return classify(Docker, err)
}

// classify maps one probe's outcome to a kind of tool. Only an exit 0 is
// available; a failure whose stderr is not recognized is failed.
func classify(tool Tool, err error) Kind {
	if err == nil {
		return KindAvailable
	}
	var failed *process.Error
	if !errors.As(err, &failed) {
		return KindFailed
	}
	switch failed.Kind {
	case process.KindNotFound:
		return KindNotInstalled
	case process.KindTimedOut, process.KindCanceled:
		return KindTimedOut
	case process.KindUnsupported:
		return KindUnsupported
	case process.KindExited:
	default:
		return KindFailed
	}
	stderr := strings.ToLower(string(failed.Stderr))
	switch tool {
	case Docker:
		// Permission first: Docker's permission message also says it could
		// not connect.
		if containsAny(stderr, permissionDenied) {
			return KindPermissionDenied
		}
		if containsAny(stderr, daemonUnreachable) {
			return KindDaemonUnreachable
		}
	case Compose:
		if containsAny(stderr, composeMissing) {
			return KindMissing
		}
	}
	return KindFailed
}

func containsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}
