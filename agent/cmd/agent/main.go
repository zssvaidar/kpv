// Command agent is the kpv agent: a local HTTP API bound to loopback on an
// ephemeral port, reachable only by the browser session that was handed the
// startup URL.
package main

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	codegencompose "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenimage "github.com/zssvaidar/kpv/agent/internal/codegen/image"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	codegentypescript "github.com/zssvaidar/kpv/agent/internal/codegen/typescript"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/generated"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/httpapi"
	"github.com/zssvaidar/kpv/agent/internal/importedit"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/probe"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sample"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
	"github.com/zssvaidar/kpv/agent/internal/version"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

func main() {
	server, err := start(os.Stdout, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		fmt.Fprintf(os.Stderr, "kpv agent: %v\n", err)
		os.Exit(1)
	}
	if err := server.Serve(); err != nil {
		fmt.Fprintf(os.Stderr, "kpv agent: %v\n", err)
		os.Exit(1)
	}
}

// start binds the API and writes the startup lines to out, returning before
// anything is served. It is separate from main so that a test can read what
// startup prints without having to stop a serving process.
//
// out is the operator's terminal and is the one place the session token is
// written: the URL has to carry it, because opening that URL is how the token
// reaches the browser. The logger deliberately gets the address only, so a
// redirected log never contains the token.
func start(out io.Writer, logger *slog.Logger) (*httpapi.Server, error) {
	guard, browser, err := newBrowser(logger)
	if err != nil {
		return nil, err
	}
	roots, err := projectfs.OpenRoots(browser, storeFile(logger), logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// The pipeline list, open and create (#48) read and write through the
	// guard the roots are authorized into.
	pipelines, err := catalog.New(roots, guard, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// The named Kafka connections (#24) are kept in a file of the agent's own
	// beside the roots store, which is what keeps them outside every root;
	// with no store there, they last as long as the process. Their reference
	// check reads the pipeline list.
	connectionsFile, err := projectfs.OpenPrivateFile(roots, connectionsStoreName)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	store := connections.Open(connectionsFile, pipelines, logger)
	// The connectivity probe (#25) writes its build context and its
	// credential env file in a private scratch directory beside the roots
	// store, and runs Docker through the probe entries of the process table.
	probeScratch, err := projectfs.OpenPrivateScratch(roots, probe.ScratchDirectoryName)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	prober := probe.New(store, probeScratch, probe.Options{Logger: logger})
	// The working copies and snapshots (#43) are files of a private tree
	// beside the roots store, outside every root; with no store there,
	// staging and apply answer unavailable. No route stages: the import
	// edit service below (#97) calls workcopy.Store.StageImported in
	// process, and nothing calls Stage yet (#77).
	workcopiesTree, err := projectfs.OpenPrivateTree(roots, workcopy.TreeName)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	workcopies, err := workcopy.New(pipelines, workcopiesTree, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// The generated-files preview and resolve (#70, slice 2) examine and
	// act through codegen behind the generated service. Three
	// generators exist today — Python's (#17), TypeScript's (#18) and
	// Go's (#19) — in the pairs below; a pipeline in one of those
	// languages does not answer unavailable. Beside whichever runtime
	// selects, every pipeline also gets the location-bound compose
	// generator (#21) and the image generator (#20) from the always-on
	// factory, so a deployed pipeline's Dockerfile previews as owned.
	generatedFiles, err := generated.New(pipelines, guard, []generated.LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageTypescript, Generator: codegentypescript.New()},
		{Language: pipeline.LanguageGo, Generator: codegengolang.New()},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{codegencompose.NewFor(location.Root, location.Directory), codegenimage.New()}
	}, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Deploy (#32, slice 1) runs through the same selection as the
	// generated-files service — Python, TypeScript and Go runtime pairs
	// beside compose (#21) and the image generator (#20) from the
	// always-on factory — plus compose's ProjectName as its namer and
	// the connection environment mapping (#68) over the connection
	// store and the .env writer. Its pre-deploy validation (#36) parses
	// each custom-code file, never running it, with one parser per
	// pipeline language, built as the conflict store builds its own:
	// Python's sidecar (#38), TypeScript's (#39) and Go's in-process
	// parser (#40). deploy.New refuses a generator language without one.
	mapping := connectionenv.New(store, secrets.New(guard, logger))
	deployer, err := deploy.New(pipelines, guard, []deploy.LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageTypescript, Generator: codegentypescript.New()},
		{Language: pipeline.LanguageGo, Generator: codegengolang.New()},
	}, []deploy.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
		{Language: pipeline.LanguageTypescript, Parser: tsparser.New(parser.Options{})},
		{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{codegencompose.NewFor(location.Root, location.Directory), codegenimage.New()}
	}, codegencompose.ProjectName, mapping, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Import (#96, slice B) runs through the same catalog — the importable
	// listing and pinning are catalog's — with one parser per detected
	// language: Python's sidecar (#38), TypeScript's (#39) and Go's
	// in-process parser (#40). It writes nothing and keeps nothing
	// between requests, so there is no store of its own to open.
	importerStore, err := importer.New(pipelines, []importer.LanguageParser{
		{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
		{Language: detect.TypeScript, Parser: tsparser.New(parser.Options{})},
		{Language: detect.Go, Parser: goparser.New(parser.Options{})},
	}, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Replay (#29) runs through the same catalog: it opens the pipeline and
	// interprets its built-in steps over internal/expression in this
	// process. A Python or TypeScript custom-code step runs its own file in
	// a short-lived python3 or node, one per message. Go custom code is not
	// run, and the answer names it. Replay itself reaches no broker.
	replayer, err := replay.New(pipelines, logger, replay.Options{RunCode: true})
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Conflict detection (#44, slice 1) runs through the same catalog with
	// one parser per pipeline language — Python's sidecar (#38),
	// TypeScript's (#39) and Go's in-process parser (#40) — so the reparse
	// at each trigger goes through the same harness the import does. It
	// keeps its snapshots in memory for this process only and writes
	// nothing, so there is no store of its own to open.
	conflictStore, err := conflicts.New(pipelines, []conflicts.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
		{Language: pipeline.LanguageTypescript, Parser: tsparser.New(parser.Options{})},
		{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})},
	}, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Import edits (#97) write a graph edit of an imported entry point back
	// into its source text and stage it, over the same catalog, importer,
	// working copies and conflict store, with one parser per pipeline
	// language for the write-back's reparse, built as the others are.
	importEdits, err := importedit.New(pipelines, importerStore, workcopies, conflictStore, []importedit.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
		{Language: pipeline.LanguageTypescript, Parser: tsparser.New(parser.Options{})},
		{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})},
	}, logger)
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	// Sample (#26, slice 1) runs through the same connection store, reading
	// the stored credentials in-process so no HTTP handler ever holds them.
	sampler := sample.New(store, logger, sample.Options{})
	server, err := httpapi.New(httpapi.Options{Logger: logger, Browser: browser, Roots: roots, Pipelines: pipelines, Connections: store, Workcopies: workcopies, Generated: generatedFiles, Deploy: deployer, Import: importerStore, ImportEdits: importEdits, Sampler: sampler, Replay: replayer, Probe: prober, Conflicts: conflictStore})
	if err != nil {
		_ = browser.Close()
		return nil, err
	}
	lines := fmt.Sprintf("kpv agent %s\nlistening on %s\nopen %s\n", version.String(), server.Addr(), server.StartupURL())
	if _, err := io.WriteString(out, lines); err != nil {
		// Nothing can reach the API if the operator never saw the URL, so a
		// terminal that cannot be written to is a failed startup, not a
		// warning: the server is closed again rather than left listening with
		// a token nobody has.
		_ = server.Close()
		return nil, fmt.Errorf("the startup lines could not be written: %w", err)
	}
	return server, nil
}

// newBrowser builds what the directory browsing endpoint reads through: the
// guard holding the authorized project roots, which starts with none, plus the
// user's home directory as a browse-only allowance. The guard is returned too,
// for the pipeline catalog, which reads and writes through it.
//
// A home directory that cannot be found or opened is not a failed startup:
// the agent still serves, and browsing is then limited to the authorized
// roots. Which home it was is not logged, only that there is none.
func newBrowser(logger *slog.Logger) (*projectfs.Guard, *projectfs.Browser, error) {
	guard, err := projectfs.New()
	if err != nil {
		return nil, nil, err
	}
	home, err := os.UserHomeDir()
	if err == nil {
		browser, browseErr := projectfs.NewBrowser(guard, home)
		if browseErr == nil {
			return guard, browser, nil
		}
		err = browseErr
	}
	logger.Warn("the home directory cannot be browsed, so only authorized project directories can", "kind", string(projectfs.KindOf(err)))
	browser, err := projectfs.NewBrowser(guard, "")
	return guard, browser, err
}

// rootsStoreName is the file the authorized project roots are kept in (#63),
// in a kpv directory of the user's config directory: $XDG_CONFIG_HOME/kpv on
// Linux, falling back to ~/.config/kpv. It is the agent's own file, never one
// inside a project or the repository.
const rootsStoreName = "roots.json"

// connectionsStoreName is the file the named Kafka connections are kept in
// (#24), beside rootsStoreName: the agent's own, 0600, never inside a
// project. It holds credentials, which is why it is there and nowhere else.
const connectionsStoreName = "connections.json"

// storeFile is where the authorized roots are stored, or "" when there is no
// config directory to keep them in, in which case they last as long as the
// process. Which directory it was is not logged.
func storeFile(logger *slog.Logger) string {
	config, err := os.UserConfigDir()
	if err != nil {
		logger.Warn("there is no user config directory, so authorized project directories are not kept across restarts")
		return ""
	}
	return filepath.Join(config, "kpv", rootsStoreName)
}
