// Structural tests: claims about the whole agent module that no behaviour can
// show.
//
// The first is #6's constraint in as many words -- no path from an API
// parameter is interpolated into a shell command anywhere. Until #37 that was
// kept by the agent having no way to run a command at all. It now has exactly
// one: internal/process may start a process, and only a Program from its fixed
// table (internal/process/programs.go), whose executable, arguments and
// environment names are written there, with no shell and nothing taken from a
// request but stdin bytes. Every other package keeps every ban: no os/exec, no
// syscall, no golang.org/x/sys, no process-spawning call, and no string
// literal naming a shell or its -c flag. Inside internal/process the bans that
// would reach around the table stay too, and so does the literal ban. Which
// packages may import internal/process is a list here; httpapi is never on it.
//
// A later issue that needs a program adds its entry to programs.go, which
// TestEveryProgramInTheTableIsWellFormed checks, and the package that runs it
// to processImporters below, with the reason. Nothing else changes here.
//
// The second is the constraint that makes this package worth having: all
// filesystem code routes through it rather than calling os directly. That is
// checked where it is visible -- which files in the module contain a
// filesystem call -- so a new route that reads a path fails here rather than
// shipping unguarded. There is no other place: internal/pipeline's store
// moved onto the guard in internal/catalog (#48), and httpapi and channel
// carry their own bans on reaching the filesystem at all.
//
// Both tests read the syntax tree of every non-test file in the module. Test
// files are excluded on purpose: a test may run a command (one of #3's does,
// to prove its output is byte-identical across processes, and
// internal/process's fakes are the test binary run again) and may touch the
// filesystem freely, and neither is ever handed an API parameter.

package projectfs

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/importer"
	"go/parser"
	"go/printer"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// moduleFile is one parsed non-test source file of the agent module.
type moduleFile struct {
	// path is relative to the module root, with forward slashes.
	path string
	// pkg is the directory the file is in, relative to the module root.
	pkg  string
	file *ast.File
	set  *token.FileSet
}

// moduleRoot walks up from this package's directory to the go.mod the module
// is defined by, so the tests below cover the whole module and not just the
// package they live in.
func moduleRoot(t *testing.T) string {
	t.Helper()
	directory, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("find this package's directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.mod")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Fatal("no go.mod above this package, so these tests cannot find the module")
		}
		directory = parent
	}
}

// parseModule parses every non-test Go file in the agent module.
func parseModule(t *testing.T) []moduleFile {
	t.Helper()
	root := moduleRoot(t)
	var out []moduleFile
	set := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && hiddenFromTheWalks(name) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		parsed, parseErr := parser.ParseFile(set, path, nil, parser.ParseComments)
		if parseErr != nil {
			return parseErr
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		relative = filepath.ToSlash(relative)
		out = append(out, moduleFile{path: relative, pkg: filepath.ToSlash(filepath.Dir(relative)), file: parsed, set: set})
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}

	// Non-vacuity: these tests are absences, so a walk that found nothing
	// would pass them both.
	packages := map[string]bool{}
	for _, file := range out {
		packages[file.pkg] = true
	}
	if len(out) < 20 || len(packages) < 6 {
		t.Fatalf("parsed %d files in %d packages of the module, which is too few for these tests to be looking at the right thing", len(out), len(packages))
	}
	for _, expected := range []string{"cmd/agent", "internal/catalog", "internal/channel", "internal/httpapi", "internal/pipeline", "internal/projectfs", "internal/version"} {
		if !packages[expected] {
			t.Fatalf("%s was not parsed, so these tests are not covering the whole module", expected)
		}
	}
	return out
}

func importsOfFile(t *testing.T, file moduleFile) []string {
	t.Helper()
	out := make([]string, 0, len(file.file.Imports))
	for _, spec := range file.file.Imports {
		out = append(out, strings.Trim(spec.Path.Value, `"`))
	}
	return out
}

// The one package that may start a process, and why. It is a single entry on
// purpose: a second package that wants to start one goes through this one.
var processAllowance = map[string]string{
	"internal/process": "runs only a Program from its fixed table (RunCompose's three entries with the one project slot validated inside process, #32/#35, RunComposeFollowing's logs entry with the same slot, #34, and RunProbe's four with their tag, context, container and env-file slots validated the same way, #25), with no shell, no caller-chosen flag, executable or environment, and a kill of the whole process group after every run",
}

// What the allowance lets internal/process do that no other package may. A
// name is the package path and the selector, resolved through the file's
// imports, so it is the same however the code is spelled.
var (
	processAllowedImports = map[string]bool{"os/exec": true, "syscall": true}
	// Every os/exec name internal/process may refer to. exec.Cmd only as
	// *exec.Cmd, the type exec.CommandContext answers: a Cmd literal, a
	// new(exec.Cmd) or a Cmd variable starts a process without the one call
	// site.
	processExecNames = map[string]bool{"CommandContext": true, "LookPath": true, "Cmd": true, "ErrWaitDelay": true}
	// The only syscall names internal/process may use: the process group, its
	// kill, and reading how the child ended.
	processSyscallNames = map[string]bool{"SysProcAttr": true, "Kill": true, "SIGKILL": true, "Signal": true, "WaitStatus": true}
)

// The packages whose non-test files may import internal/process, and why.
// #51 and #36 add theirs here rather than making another exception.
var processImporters = map[string]string{
	"internal/deploy":       "runs docker compose up/down/ps for a deploy and runtime status, follows container logs, and removes a host-mode pipeline's old bridge network, through RunCompose, RunComposeStreaming, RunComposeFollowing and RemoveProjectNetwork only (#32, #34, #35, #45)",
	"internal/probe":        "builds the connectivity probe's image and runs and removes one probe container, through RunProbe only (#25)",
	"internal/parser":       "runs a parser sidecar (#37, #38, #39)",
	"internal/prereq":       "runs the Docker, Compose, python3 and node probes (#51)",
	"internal/pythonparser": "looks up the PythonParser entry it hands to parser.SidecarScript (#38)",
	"internal/replay":       "runs a custom-code step's Python or TypeScript file for a local replay, through Run with the PythonCode and NodeCode entries only (#29)",
	"internal/tsparser":     "looks up the NodeParser entry it hands to parser.SidecarScript (#39)",
}

const processPackage = "github.com/zssvaidar/kpv/agent/internal/process"

// guardedImports are the standard packages both tests below match names
// from. Each must be imported under its own name, never renamed, dot- or
// blank-imported, so that a name written os.StartProcess or filepath.Abs is
// the only way to write it. The value is the name.
var guardedImports = map[string]string{
	"os": "os", "os/exec": "exec", "syscall": "syscall",
	"path/filepath": "filepath", "io/ioutil": "ioutil", "io/fs": "fs",
}

// bannedReferences are names no package may refer to at all, called or not:
// a function value starts a process as well as a call does.
var bannedReferences = map[string]string{
	"os.StartProcess":       "starts a process",
	"os.ProcAttr":           "describes a process to start",
	"exec.Command":          "runs a command without a context",
	"syscall.Exec":          "replaces this process with a command",
	"syscall.ForkExec":      "forks and runs a command",
	"syscall.StartProcess":  "starts a process",
	"syscall.CreateProcess": "starts a process",
}

// bannedLiterals are the shell names and the flags that hand a shell a
// string to interpret. Either one appearing, as a literal or a constant
// expression of literals, is the thing this test is about, in every package,
// internal/process included. internal/process/programs_test.go reads this
// list from here.
var bannedLiterals = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "cmd": true,
	"cmd.exe": true, "powershell": true, "powershell.exe": true, "pwsh": true,
	"/bin/sh": true, "/bin/bash": true, "/usr/bin/sh": true, "/usr/bin/bash": true,
	"-c": true, "/c": true, "-Command": true,
}

// resolver names what a selector refers to through one file's imports.
type resolver map[string]string

func resolverOf(file *ast.File) resolver {
	out := resolver{}
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if spec.Name != nil {
			name = spec.Name.Name
		}
		out[name] = path
	}
	return out
}

// name answers a selector on a guarded package as "<own name>.<selector>",
// and "" for anything else.
func (r resolver) name(selector *ast.SelectorExpr) string {
	ident, ok := selector.X.(*ast.Ident)
	if !ok || ident.Obj != nil {
		// A selector on a local variable that happens to be called exec is
		// not the package.
		return ""
	}
	own, guarded := guardedImports[r[ident.Name]]
	if !guarded {
		return ""
	}
	return own + "." + selector.Sel.Name
}

// importNameViolations refuses a guarded package imported under another name.
func importNameViolations(file moduleFile) []string {
	var out []string
	for _, spec := range file.file.Imports {
		path, _ := strconv.Unquote(spec.Path.Value)
		own, guarded := guardedImports[path]
		if guarded && spec.Name != nil && spec.Name.Name != own {
			out = append(out, fmt.Sprintf("%s imports %s as %s; it is imported under its own name only, so the bans on its names cannot be spelled around", file.path, path, spec.Name.Name))
		}
	}
	return out
}

// constantStrings folds every package-level and local string constant whose
// value is literals and other such constants, so `const a = "s"; a + "h"` is
// seen as "sh".
func constantStrings(files []moduleFile) map[string]string {
	known := map[string]string{}
	for range 4 {
		for _, file := range files {
			ast.Inspect(file.file, func(node ast.Node) bool {
				declaration, ok := node.(*ast.GenDecl)
				if !ok || declaration.Tok != token.CONST {
					return true
				}
				for _, spec := range declaration.Specs {
					value, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for index, name := range value.Names {
						if index < len(value.Values) {
							if text, ok := foldString(value.Values[index], known); ok {
								known[name.Name] = text
							}
						}
					}
				}
				return true
			})
		}
	}
	return known
}

// foldString evaluates a string constant expression of literals, parentheses,
// + and known constants.
func foldString(expression ast.Expr, known map[string]string) (string, bool) {
	switch typed := expression.(type) {
	case *ast.BasicLit:
		if typed.Kind != token.STRING {
			return "", false
		}
		text, err := strconv.Unquote(typed.Value)
		return text, err == nil
	case *ast.ParenExpr:
		return foldString(typed.X, known)
	case *ast.Ident:
		text, ok := known[typed.Name]
		return text, ok
	case *ast.BinaryExpr:
		if typed.Op != token.ADD {
			return "", false
		}
		left, ok := foldString(typed.X, known)
		if !ok {
			return "", false
		}
		right, ok := foldString(typed.Y, known)
		return left + right, ok
	}
	return "", false
}

// commandScan is what scanForCommands found: every violation, and what the
// module-wide checks after it need.
type commandScan struct {
	violations          []string
	processImportsExec  bool
	commandContextRefs  int
	forTestDeclaredIn   string
	forTestReferencedIn []string
}

// scanForCommands applies every rule of TestNothingInTheAgentCanRunACommand
// to files. It is a function of the files alone so planted violations can be
// fed to it (TestTheCommandScanCatchesEveryPlantedViolation).
func scanForCommands(files []moduleFile) commandScan {
	var scan commandScan
	byPackage := map[string][]moduleFile{}
	for _, file := range files {
		byPackage[file.pkg] = append(byPackage[file.pkg], file)
	}
	constants := map[string]map[string]string{}
	for pkg, members := range byPackage {
		constants[pkg] = constantStrings(members)
	}
	report := func(format string, args ...any) {
		scan.violations = append(scan.violations, fmt.Sprintf(format, args...))
	}

	for _, file := range files {
		_, allowed := processAllowance[file.pkg]
		scan.violations = append(scan.violations, importNameViolations(file)...)
		for _, spec := range file.file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			switch {
			case strings.HasPrefix(path, "golang.org/x/sys"):
				report("%s imports %s, which reaches exec and fork directly", file.path, path)
			case (path == "os/exec" || path == "syscall") && (!allowed || !processAllowedImports[path]):
				report("%s imports %s; only internal/process may start a process, so no path from an API parameter can reach a command", file.path, path)
			case path == processPackage:
				if _, may := processImporters[file.pkg]; !may {
					report("%s imports internal/process, and %s is not on the list of packages that may", file.path, file.pkg)
				}
			}
			if allowed && path == "os/exec" {
				scan.processImportsExec = true
			}
		}

		names := resolverOf(file.file)
		var parents []ast.Node
		ast.Inspect(file.file, func(node ast.Node) bool {
			if node == nil {
				parents = parents[:len(parents)-1]
				return true
			}
			var parent ast.Node
			if len(parents) > 0 {
				parent = parents[len(parents)-1]
			}
			parents = append(parents, node)

			switch typed := node.(type) {
			case *ast.FuncDecl:
				if typed.Recv == nil && typed.Name.Name == "ForTest" && allowed {
					scan.forTestDeclaredIn = file.path
				}
			case *ast.Ident:
				if typed.Name == "ForTest" {
					scan.forTestReferencedIn = append(scan.forTestReferencedIn, file.path)
				}
			case *ast.SelectorExpr:
				name := names.name(typed)
				if name == "" {
					return true
				}
				if why, banned := bannedReferences[name]; banned {
					report("%s refers to %s, which %s", file.path, name, why)
				}
				pkg, selector, _ := strings.Cut(name, ".")
				switch {
				case pkg == "exec" && allowed:
					if !processExecNames[selector] {
						report("%s uses exec.%s, which is not on the list internal/process may use", file.path, selector)
					}
					if selector == "CommandContext" {
						scan.commandContextRefs++
					}
					if _, pointer := parent.(*ast.StarExpr); selector == "Cmd" && !pointer {
						report("%s uses exec.Cmd other than as *exec.Cmd; a Cmd literal, new(exec.Cmd) or a Cmd variable starts a process without exec.CommandContext", file.path)
					}
				case pkg == "syscall" && allowed:
					if !processSyscallNames[selector] {
						report("%s uses syscall.%s, which is not on the list internal/process may use", file.path, selector)
					}
				}
			case *ast.BasicLit, *ast.BinaryExpr:
				expression := typed.(ast.Expr)
				if _, inner := parent.(*ast.BinaryExpr); inner {
					// Folded as part of the expression it is in.
					if _, isLiteral := typed.(*ast.BasicLit); !isLiteral {
						return true
					}
				}
				if text, ok := foldString(expression, constants[file.pkg]); ok && bannedLiterals[text] {
					report("%s has %s in it, which is %q: a shell or the flag that hands one a string to interpret", file.path, renderedExpression(file, expression), text)
				}
			}
			return true
		})
	}
	return scan
}

func renderedExpression(file moduleFile, node ast.Node) string {
	var out strings.Builder
	if err := printer.Fprint(&out, file.set, node); err != nil {
		return "an expression"
	}
	return out.String()
}

// No path from an API parameter is interpolated into a shell command: only
// internal/process can start a process, only a fixed-table program, and never
// a shell.
func TestNothingInTheAgentCanRunACommand(t *testing.T) {
	t.Parallel()
	if len(processAllowance) != 1 {
		t.Fatalf("processAllowance has %d entries; exactly one package may start a process", len(processAllowance))
	}
	scan := scanForCommands(parseModule(t))
	for _, violation := range scan.violations {
		t.Error(violation)
	}
	// The allowance cannot go stale: if internal/process stops importing
	// os/exec, the entry above is allowing nothing and has to go.
	if !scan.processImportsExec {
		t.Error("internal/process no longer imports os/exec, so its allowance here is stale")
	}
	if scan.commandContextRefs != 1 {
		t.Errorf("internal/process refers to exec.CommandContext in %d places, want exactly one", scan.commandContextRefs)
	}
	// ForTest builds an arbitrary Program. Only the file declaring it may
	// name it; any other non-test file that does is shipping a way around
	// the table.
	if scan.forTestDeclaredIn == "" {
		t.Fatal("no file in internal/process declares ForTest, so this test is not checking who names it")
	}
	for _, path := range scan.forTestReferencedIn {
		if path != scan.forTestDeclaredIn {
			t.Errorf("%s refers to ForTest, which only tests may use", path)
		}
	}
}

// Each way around the rules above that review found, planted in a file of
// its own and fed to the same scan, so a regression in the matcher fails
// here rather than letting the next one through.
func TestTheCommandScanCatchesEveryPlantedViolation(t *testing.T) {
	t.Parallel()
	plants := []struct {
		name, pkg, source, want string
	}{
		{"exec imported elsewhere", "internal/version", `import "os/exec"; var _ = exec.LookPath`, "imports os/exec"},
		{"syscall imported elsewhere", "internal/version", `import "syscall"; var _ = syscall.Getpid`, "imports syscall"},
		{"x/sys anywhere", "internal/process", `import _ "golang.org/x/sys/unix"`, "golang.org/x/sys/unix"},
		{"x/sys aliased", "internal/process", `import u "golang.org/x/sys/unix"; var _ = u.Exec`, "golang.org/x/sys/unix"},
		{"renamed syscall", "internal/process", `import sc "syscall"; var _ = sc.ForkExec`, "imports syscall as sc"},
		{"renamed syscall reaches ForkExec", "internal/process", `import sc "syscall"; func f() { sc.ForkExec("x", nil, nil) }`, "syscall.ForkExec"},
		{"renamed syscall name off the list", "internal/process", `import sc "syscall"; var _ = sc.Getpid`, "syscall.Getpid"},
		{"renamed exec", "internal/process", `import ex "os/exec"; var _ = ex.Command("x")`, "exec.Command,"},
		{"dot exec", "internal/process", `import . "os/exec"; var _ = Command`, "imports os/exec as ."},
		{"blank os", "internal/version", `import _ "os"`, "imports os as _"},
		{"renamed os in process", "internal/process", `import o "os"; func f() { o.StartProcess("x", nil, nil) }`, "os.StartProcess"},
		{"renamed os elsewhere", "internal/version", `import o "os"; func f() { o.StartProcess("x", nil, nil) }`, "os.StartProcess"},
		{"StartProcess as a value", "internal/version", `import "os"; var f = os.StartProcess`, "os.StartProcess"},
		{"Command as a value", "internal/process", `import "os/exec"; var f = exec.Command`, "exec.Command,"},
		{"Cmd literal", "internal/process", `import "os/exec"; func f() { _ = (&exec.Cmd{Path: "/x"}).Start() }`, "exec.Cmd other than"},
		{"new Cmd", "internal/process", `import "os/exec"; func f() { _ = new(exec.Cmd).Start() }`, "exec.Cmd other than"},
		{"Cmd variable", "internal/process", `import "os/exec"; func f() { var c exec.Cmd; c.Path = "/x"; _ = c.Start() }`, "exec.Cmd other than"},
		{"exec name off the list", "internal/process", `import "os/exec"; var _ = exec.ErrNotFound`, "exec.ErrNotFound"},
		{"escaped -c", "internal/process", `var _ = "\x2dc"`, `"-c"`},
		{"raw sh", "internal/version", "var _ = `sh`", `"sh"`},
		{"concatenated sh", "internal/process", `var _ = "s" + "h"`, `"sh"`},
		{"concatenated through a constant", "internal/process", `const half = "/bin/"; var _ = half + ("ba" + "sh")`, `"/bin/bash"`},
		{"new importer", "internal/catalog", `import "github.com/zssvaidar/kpv/agent/internal/process"; var _ process.Kind`, "not on the list"},
		{"renamed filepath", "internal/version", `import fp "path/filepath"; var _ = fp.Abs`, "imports path/filepath as fp"},
	}
	for _, plant := range plants {
		t.Run(plant.name, func(t *testing.T) {
			t.Parallel()
			set := token.NewFileSet()
			parsed, err := parser.ParseFile(set, "plant.go", "package plant\n"+plant.source+"\n", parser.ParseComments)
			if err != nil {
				t.Fatalf("parse the plant: %v", err)
			}
			scan := scanForCommands([]moduleFile{{path: plant.pkg + "/plant.go", pkg: plant.pkg, file: parsed, set: set}})
			for _, violation := range scan.violations {
				if strings.Contains(violation, plant.want) {
					return
				}
			}
			t.Fatalf("the scan missed it; it found %q, want one mentioning %q", scan.violations, plant.want)
		})
	}

	// The counts the module-wide test checks, through an alias as well.
	set := token.NewFileSet()
	parsed, err := parser.ParseFile(set, "plant.go", `package plant
import ex "os/exec"
import "context"
var _ = ex.CommandContext(context.Background(), "x")
var _ = ex.CommandContext
func ForTest() {}
var _ = ForTest
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	scan := scanForCommands([]moduleFile{{path: "internal/process/plant.go", pkg: "internal/process", file: parsed, set: set}})
	if scan.commandContextRefs != 2 || !scan.processImportsExec {
		t.Fatalf("an aliased exec.CommandContext counted %d times, import seen %v", scan.commandContextRefs, scan.processImportsExec)
	}
	other := token.NewFileSet()
	elsewhere, err := parser.ParseFile(other, "plant.go", "package plant\nimport p \"github.com/zssvaidar/kpv/agent/internal/process\"\nvar _ = p.ForTest\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	scan = scanForCommands([]moduleFile{{path: "internal/parser/plant.go", pkg: "internal/parser", file: elsewhere, set: other}})
	if len(scan.forTestReferencedIn) != 1 {
		t.Fatalf("an aliased ForTest reference was not seen: %v", scan.forTestReferencedIn)
	}
}

// --- round 3: internal/process checked with real types, and the routes to a
// process that are not os/exec at all ------------------------------------

// processImportAllowlist is every package internal/process's non-test files
// may import. It is an allowlist, so reflect, unsafe, plugin, cgo's "C" and
// anything else that could reach around the rules below fail by being
// absent.
var processImportAllowlist = map[string]bool{
	"bytes": true, "context": true, "errors": true, "fmt": true, "os": true,
	"os/exec": true, "path/filepath": true, "strings": true, "sync": true,
	"syscall": true, "time": true,
}

// processObjectAllowlist is every package-level name of os, os/exec and
// syscall internal/process may use, resolved by the type checker, so no
// spelling, alias or function value reaches another.
var processObjectAllowlist = map[string]map[string]bool{
	"os/exec": {"CommandContext": true, "LookPath": true, "ErrWaitDelay": true, "Cmd": true},
	// os.Stat is RunCompose's working-directory validation (#32): the
	// compose entry point stats the caller's directory to refuse a
	// missing or non-directory path before anything starts. It reads a
	// description only; nothing is opened through it.
	"os":      {"Getenv": true, "LookupEnv": true, "ProcessState": true, "Stat": true},
	"syscall": processSyscallNames,
}

// cmdSelections is every field and method of exec.Cmd internal/process may
// select. Path, Run, Output, CombinedOutput and the pipes are not on it, so
// the one command cannot be pointed at another executable or run another
// way. Args only as Args[...], so the argument list is the program's.
var cmdSelections = map[string]bool{
	"Args": true, "Env": true, "Dir": true, "Stdin": true, "Stdout": true, "Stderr": true,
	"WaitDelay": true, "SysProcAttr": true, "Cancel": true, "Process": true,
	"ProcessState": true, "Start": true, "Wait": true,
}

// runnerFunction is the one function in internal/process that may hold a
// command: the exec.CommandContext call, every *exec.Cmd and every use of
// exec.Cmd are inside it. It was Run until #32: RunCompose (compose.go)
// runs the same table entries through the one core with a validated
// project slot and working directory, so the core is the private execute
// both entry points call, and Run itself holds no command any more.
const runnerFunction = "execute"

// lockedImporter shares one importer between the parallel tests that type
// check: the packages it answers are complete and never change, but its
// cache is not safe for concurrent use.
type lockedImporter struct {
	mu       sync.Mutex
	importer types.Importer
}

func (l *lockedImporter) Import(path string) (*types.Package, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.importer.Import(path)
}

var sharedImporter = sync.OnceValue(func() types.Importer {
	return &lockedImporter{importer: importer.Default()}
})

// processFileSet reports whether a file of internal/process is in the unix
// set (unix true) or the non-unix set. A file with no constraint is in both.
// Any other constraint is refused by processConstraintViolations, and such a
// file is put in both sets, so it is type checked whatever it says.
func processFileSet(file *ast.File, unix bool) bool {
	for _, group := range file.Comments {
		for _, comment := range group.List {
			if !constraint.IsGoBuild(comment.Text) {
				continue
			}
			expression, err := constraint.Parse(comment.Text)
			if err != nil {
				return true
			}
			switch expression.String() {
			case "unix":
				return unix
			case "!unix":
				return !unix
			}
			return true
		}
	}
	return true
}

// goosAndGoarch are the names a file name can end in to constrain it, as
// in plant_linux.go or plant_amd64.go.
var goosAndGoarch = map[string]bool{}

func init() {
	for _, name := range strings.Fields(`aix android darwin dragonfly freebsd hurd illumos ios js linux nacl netbsd openbsd plan9 solaris wasip1 windows zos
		386 amd64 amd64p32 arm armbe arm64 arm64be loong64 mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc sparc64 wasm`) {
		goosAndGoarch[name] = true
	}
}

// processConstraintViolations refuses every build constraint in
// internal/process but //go:build unix and //go:build !unix, a // +build
// line, and a file name ending in a GOOS or GOARCH. With only those two sets,
// type checking both covers every file that can build anywhere: no cgo,
// custom-tag or per-architecture file can hide from it.
func processConstraintViolations(files []moduleFile) []string {
	var out []string
	for _, file := range files {
		for _, group := range file.file.Comments {
			for _, comment := range group.List {
				switch {
				case constraint.IsPlusBuild(comment.Text):
					out = append(out, fmt.Sprintf("%s has a // +build line; internal/process files carry only //go:build unix or //go:build !unix", file.path))
				case constraint.IsGoBuild(comment.Text):
					expression, err := constraint.Parse(comment.Text)
					if err != nil || (expression.String() != "unix" && expression.String() != "!unix") {
						out = append(out, fmt.Sprintf("%s is built under %q; internal/process files carry only //go:build unix or //go:build !unix, so both sets can be type checked", file.path, comment.Text))
					}
				}
			}
		}
		stem := strings.TrimSuffix(filepath.Base(file.path), ".go")
		parts := strings.Split(stem, "_")
		for _, part := range parts[1:] {
			if goosAndGoarch[part] {
				out = append(out, fmt.Sprintf("%s is constrained by its name (_%s); internal/process files carry only //go:build unix or //go:build !unix", file.path, part))
			}
		}
	}
	return out
}

// processTypeViolations applies the constraint rule above, then type checks
// internal/process twice, once as the unix file set and once as the
// non-unix one (both against the standard library this test runs with), and
// applies the allowlists to each.
func processTypeViolations(files []moduleFile) []string {
	out := processConstraintViolations(files)
	seen := map[string]bool{}
	for _, unix := range []bool{true, false} {
		var set []moduleFile
		for _, file := range files {
			if processFileSet(file.file, unix) {
				set = append(set, file)
			}
		}
		label := "the unix set"
		if !unix {
			label = "the non-unix set"
		}
		for _, violation := range typedSetViolations(set, label) {
			if !seen[violation] {
				seen[violation] = true
				out = append(out, violation)
			}
		}
	}
	return out
}

// containsFunc reports whether values of t can hold a function: a func,
// chan or pointer type, an interface other than error, or anything built
// from one.
func containsFunc(t types.Type, visited map[types.Type]bool) bool {
	if visited[t] {
		return false
	}
	visited[t] = true
	if types.Identical(t, types.Universe.Lookup("error").Type()) {
		return false
	}
	switch typed := t.Underlying().(type) {
	case *types.Signature, *types.Chan, *types.Pointer, *types.Interface:
		return true
	case *types.Struct:
		for index := range typed.NumFields() {
			if containsFunc(typed.Field(index).Type(), visited) {
				return true
			}
		}
	case *types.Map:
		return containsFunc(typed.Key(), visited) || containsFunc(typed.Elem(), visited)
	case *types.Slice:
		return containsFunc(typed.Elem(), visited)
	case *types.Array:
		return containsFunc(typed.Elem(), visited)
	}
	return false
}

// rootIdent is the variable an expression such as a.b[c].d or *p starts
// from.
func rootIdent(expression ast.Expr) *ast.Ident {
	for {
		switch typed := expression.(type) {
		case *ast.Ident:
			return typed
		case *ast.SelectorExpr:
			expression = typed.X
		case *ast.IndexExpr:
			expression = typed.X
		case *ast.StarExpr:
			expression = typed.X
		case *ast.ParenExpr:
			expression = typed.X
		default:
			return nil
		}
	}
}

// typedSetViolations type checks one file set of internal/process and
// applies the allowlists. Every way the type checker can tell an exec.Cmd is
// made, copied, selected, started or handed out of Run is covered here.
func typedSetViolations(files []moduleFile, label string) []string {
	var out []string
	report := func(file moduleFile, node ast.Node, format string, args ...any) {
		out = append(out, fmt.Sprintf("%s:%d: %s", file.path, file.set.Position(node.Pos()).Line, fmt.Sprintf(format, args...)))
	}
	if len(files) == 0 {
		return []string{"no file of internal/process is in " + label + ", so nothing was type checked"}
	}
	var syntax []*ast.File
	for _, file := range files {
		syntax = append(syntax, file.file)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	config := types.Config{Importer: sharedImporter(), Error: func(err error) {
		out = append(out, fmt.Sprintf("internal/process (%s) does not type check, so nothing in it can be vouched for: %v", label, err))
	}}
	pkg, _ := config.Check("internal/process", files[0].set, syntax, info)
	if pkg == nil {
		return out
	}
	var cmd types.Type
	for _, imported := range pkg.Imports() {
		if imported.Path() == "os/exec" {
			cmd = imported.Scope().Lookup("Cmd").Type()
		}
	}
	isCmd := func(t types.Type) bool { return cmd != nil && types.Identical(t, cmd) }
	isCmdPointer := func(t types.Type) bool {
		pointer, ok := t.(*types.Pointer)
		return ok && isCmd(pointer.Elem())
	}
	isPackageVar := func(ident *ast.Ident) bool {
		variable, ok := info.Uses[ident].(*types.Var)
		return ok && variable.Parent() == pkg.Scope()
	}
	// No package-level variable can hold a function, so nothing execute makes
	// can be left where another package reaches it.
	for _, name := range pkg.Scope().Names() {
		if variable, ok := pkg.Scope().Lookup(name).(*types.Var); ok && containsFunc(variable.Type(), map[types.Type]bool{}) {
			out = append(out, fmt.Sprintf("internal/process (%s) has the package-level variable %s of type %s, which can hold a function", label, name, variable.Type()))
		}
	}

	commandContextCalls := 0
	cancelClosures := 0
	for _, file := range files {
		for _, spec := range file.file.Imports {
			path, _ := strconv.Unquote(spec.Path.Value)
			if !processImportAllowlist[path] {
				report(file, spec, "imports %s, which is not on the list internal/process may import", path)
			}
		}
		// The parent of each node.
		parents := map[ast.Node]ast.Node{}
		var stack []ast.Node
		ast.Inspect(file.file, func(node ast.Node) bool {
			if node == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			if len(stack) > 0 {
				parents[node] = stack[len(stack)-1]
			}
			stack = append(stack, node)
			return true
		})
		inRunner := func(node ast.Node) bool {
			for at := node; at != nil; at = parents[at] {
				if function, ok := at.(*ast.FuncDecl); ok {
					return function.Recv == nil && function.Name.Name == runnerFunction
				}
			}
			return false
		}
		cmdSelection := func(expression ast.Expr, name string) bool {
			selector, ok := expression.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			selection := info.Selections[selector]
			return selection != nil && selection.Obj().Pkg() != nil && selection.Obj().Pkg().Path() == "os/exec" && selection.Obj().Name() == name
		}
		packageVarTarget := func(node ast.Node, target ast.Expr) {
			if root := rootIdent(target); root != nil && isPackageVar(root) {
				report(file, node, "writes to the package-level variable %s; package-level variables keep their initial values, so nothing execute makes can be left in one", root.Name)
			}
		}

		ast.Inspect(file.file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.FuncLit:
				// The one function literal is the command's Cancel, assigned
				// in execute. Nothing can read it back (Cancel is selected only
				// as an assignment's target), so it cannot leave execute; any
				// other closure could carry the command or the call out.
				assign, _ := parents[typed].(*ast.AssignStmt)
				allowed := false
				if assign != nil && inRunner(assign) && len(assign.Lhs) == len(assign.Rhs) {
					for index, right := range assign.Rhs {
						if right == typed && cmdSelection(assign.Lhs[index], "Cancel") {
							allowed = true
						}
					}
				}
				if !allowed {
					report(file, typed, "has a function literal other than the command's Cancel in %s; a closure could carry the command or exec.CommandContext out of it", runnerFunction)
				} else {
					cancelClosures++
				}
			case *ast.AssignStmt:
				if typed.Tok != token.DEFINE {
					for _, target := range typed.Lhs {
						packageVarTarget(typed, target)
					}
				}
			case *ast.IncDecStmt:
				packageVarTarget(typed, typed.X)
			case *ast.RangeStmt:
				if typed.Tok == token.ASSIGN {
					for _, target := range []ast.Expr{typed.Key, typed.Value} {
						if target != nil {
							packageVarTarget(typed, target)
						}
					}
				}
			case *ast.UnaryExpr:
				if typed.Op == token.AND {
					if root := rootIdent(typed.X); root != nil && isPackageVar(root) {
						report(file, typed, "takes the address of the package-level variable %s", root.Name)
					}
				}
			case *ast.FuncType:
				if typed.TypeParams != nil && len(typed.TypeParams.List) > 0 {
					report(file, typed, "declares type parameters; internal/process has no generics, so no type argument can make an exec.Cmd")
				}
			case *ast.TypeSpec:
				if typed.TypeParams != nil && len(typed.TypeParams.List) > 0 {
					report(file, typed, "declares a generic type; internal/process has no generics")
				}
			case *ast.Ident:
				if _, instance := info.Instances[typed]; instance {
					report(file, typed, "instantiates the generic %s; internal/process instantiates none", typed.Name)
				}
				object := info.Uses[typed]
				if object == nil || object.Pkg() == nil || object.Parent() != object.Pkg().Scope() {
					return true
				}
				allowed, guarded := processObjectAllowlist[object.Pkg().Path()]
				if !guarded {
					return true
				}
				if !allowed[object.Name()] {
					report(file, typed, "uses %s.%s, which is not on the list internal/process may use", object.Pkg().Path(), object.Name())
					return true
				}
				if object.Pkg().Path() != "os/exec" {
					return true
				}
				switch object.Name() {
				case "CommandContext":
					selector, _ := parents[typed].(*ast.SelectorExpr)
					call, _ := parents[selector].(*ast.CallExpr)
					if selector == nil || call == nil || call.Fun != selector {
						report(file, typed, "uses exec.CommandContext other than as the callee of a call; a function value would let it be called from anywhere")
						return true
					}
					commandContextCalls++
					if !inRunner(call) {
						report(file, typed, "calls exec.CommandContext outside %s", runnerFunction)
					}
				case "Cmd":
					if !inRunner(typed) {
						report(file, typed, "names exec.Cmd outside %s", runnerFunction)
					}
				}
			case *ast.SelectorExpr:
				selection := info.Selections[typed]
				if selection == nil || selection.Obj().Pkg() == nil || selection.Obj().Pkg().Path() != "os/exec" {
					return true
				}
				name := selection.Obj().Name()
				if !cmdSelections[name] {
					report(file, typed, "selects exec.Cmd's %s, which is not on the list internal/process may select", name)
				}
				switch name {
				case "Args":
					if _, indexed := parents[typed].(*ast.IndexExpr); !indexed {
						report(file, typed, "uses exec.Cmd's Args other than as Args[...]; the argument list is the program's")
					}
				case "Start", "Wait":
					if call, ok := parents[typed].(*ast.CallExpr); !ok || call.Fun != typed {
						report(file, typed, "uses exec.Cmd's %s other than as the callee of a call; a method value would carry the command out", name)
					}
				case "Cancel":
					assign, ok := parents[typed].(*ast.AssignStmt)
					target := false
					if ok {
						for _, left := range assign.Lhs {
							target = target || left == typed
						}
					}
					if !target {
						report(file, typed, "reads exec.Cmd's Cancel; it is only assigned, so the closure in it cannot leave %s", runnerFunction)
					}
				}
				if !inRunner(typed) {
					report(file, typed, "selects exec.Cmd's %s outside %s", name, runnerFunction)
				}
			case *ast.CallExpr:
				if ident, ok := typed.Fun.(*ast.Ident); ok && len(typed.Args) == 1 {
					if builtin, ok := info.Uses[ident].(*types.Builtin); ok && builtin.Name() == "new" && isCmd(info.Types[typed.Args[0]].Type) {
						report(file, typed, "makes an exec.Cmd with new")
					}
				}
			}
			if expression, ok := node.(ast.Expr); ok {
				if value, known := info.Types[expression]; known && value.IsValue() {
					if isCmd(value.Type) {
						report(file, expression, "has a value of type exec.Cmd (a literal, a copy or a dereference); the only command is the *exec.Cmd exec.CommandContext answers")
					}
					if isCmdPointer(value.Type) && !inRunner(expression) {
						report(file, expression, "has a *exec.Cmd outside %s", runnerFunction)
					}
				}
			}
			return true
		})
	}
	if commandContextCalls != 1 {
		out = append(out, fmt.Sprintf("internal/process (%s) calls exec.CommandContext %d times, want exactly once", label, commandContextCalls))
	}
	if cancelClosures > 1 {
		out = append(out, fmt.Sprintf("internal/process (%s) assigns %d Cancel closures, want at most one", label, cancelClosures))
	}
	return out
}

// importsAnywhere are packages no file of the module may import, test files
// included: each starts a process without os/exec or syscall in the
// importing file. "C" is cgo, whose C.system runs a shell; net/http/cgi runs
// the program its Handler names; plugin loads and runs code.
var importsAnywhere = map[string]string{
	"C":            "is cgo, which can call system() or exec*() with no Go call to see",
	"net/http/cgi": "runs the program its Handler names",
	"plugin":       "loads and runs code from a file",
}

// importsOutsideTests are packages no non-test file may import: each runs
// the go command. Tests may, and this one does, to type check
// internal/process.
var importsOutsideTests = map[string]string{
	"go/build":    "runs the go command",
	"go/importer": "runs the go command to find export data",
}

// nonGoSources are the extensions of files the go command compiles or links
// into a package beside its .go files. None is read by the scans here, so
// none may exist in the module.
var nonGoSources = map[string]bool{
	".s": true, ".S": true, ".sx": true, ".c": true, ".cc": true, ".cxx": true,
	".cpp": true, ".m": true, ".h": true, ".hh": true, ".hpp": true, ".hxx": true,
	".f": true, ".F": true, ".for": true, ".f90": true, ".swig": true,
	".swigcxx": true, ".syso": true,
}

// moduleWideViolations checks one file of the module, test or not, by its
// path and, for a .go file, its imports.
func moduleWideViolations(path string, file *ast.File) []string {
	var out []string
	if nonGoSources[filepath.Ext(path)] {
		out = append(out, fmt.Sprintf("%s is a source the go command builds into a package, and none of the scans here read it", path))
	}
	if file == nil {
		return out
	}
	test := strings.HasSuffix(path, "_test.go")
	for _, spec := range file.Imports {
		imported, _ := strconv.Unquote(spec.Path.Value)
		if why, banned := importsAnywhere[imported]; banned {
			out = append(out, fmt.Sprintf("%s imports %q, which %s", path, imported, why))
		}
		if why, banned := importsOutsideTests[imported]; banned && !test {
			out = append(out, fmt.Sprintf("%s imports %q, which %s", path, imported, why))
		}
	}
	return out
}

// hiddenFromTheWalks reports whether parseModule and the other walks skip a
// directory by its name: testdata and a name starting with . (the go
// command's own ./... skips those and _, but builds any of them a package
// imports).
func hiddenFromTheWalks(name string) bool {
	return name == "testdata" || strings.HasPrefix(name, ".")
}

// walkProblems walks root as parseModule does and answers every directory
// holding a .go file it reads, and a problem for each place the go command
// could build a package from that the walk would not read: a testdata or
// .-prefixed directory with a .go file anywhere under it, and any symbolic
// link to a directory, which filepath.WalkDir does not follow.
func walkProblems(root string) (map[string]bool, []string, error) {
	scanned := map[string]bool{}
	var problems []string
	holdsGo := func(directory string) bool {
		found := false
		_ = filepath.WalkDir(directory, func(_ string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && strings.HasSuffix(entry.Name(), ".go") {
				found = true
				return filepath.SkipAll
			}
			return nil
		})
		return found
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		relative = filepath.ToSlash(relative)
		if entry.Type()&fs.ModeSymlink != 0 {
			if target, statErr := os.Stat(path); statErr == nil && target.IsDir() {
				problems = append(problems, fmt.Sprintf("%s is a symbolic link to a directory, which the walks here do not follow and the go command builds from", relative))
			}
			return nil
		}
		if entry.IsDir() {
			if path != root && hiddenFromTheWalks(entry.Name()) {
				if holdsGo(path) {
					problems = append(problems, fmt.Sprintf("%s holds Go files the walks here skip, and the go command builds a package there if anything imports it", relative))
				}
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".go") {
			scanned[filepath.Dir(path)] = true
		}
		return nil
	})
	return scanned, problems, err
}

// unscannedPackages asks the go command which directories of the module it
// builds for every package and its tests, and answers each one the walk did
// not read. The go command is run from a test, which may run one.
func unscannedPackages(root string, scanned map[string]bool) ([]string, error) {
	command := exec.Command("go", "list", "-deps", "-test", "-f", "{{.Dir}}", "./...")
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w", root, err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	realScanned := map[string]bool{}
	for directory := range scanned {
		if resolved, err := filepath.EvalSymlinks(directory); err == nil {
			realScanned[resolved] = true
		}
	}
	var out []string
	for _, directory := range strings.Fields(string(output)) {
		resolved, err := filepath.EvalSymlinks(directory)
		if err != nil {
			resolved = directory
		}
		if (resolved == resolvedRoot || strings.HasPrefix(resolved, resolvedRoot+string(filepath.Separator))) && !realScanned[resolved] {
			out = append(out, resolved)
		}
	}
	return out, nil
}

// Every package the go command builds from this module is one the walks
// read: none hides in testdata, a .-prefixed directory or behind a symbolic
// link, and go list -deps -test ./... names no module directory the walk
// did not read.
func TestEveryPackageTheGoCommandBuildsIsScanned(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	scanned, problems, err := walkProblems(root)
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
	for _, problem := range problems {
		t.Error(problem)
	}
	if len(scanned) < 10 {
		t.Fatalf("the walk read Go files in only %d directories", len(scanned))
	}
	missed, err := unscannedPackages(root, scanned)
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range missed {
		t.Errorf("the go command builds %s, which the walks here did not read", directory)
	}
}

// The walk refuses each hiding place, planted in a scratch module, and the
// go list cross-check catches a package the walk skipped.
func TestTheWalkRefusesEveryPlantedHidingPlace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "go.mod"), "module plant\n\ngo 1.21\n")
	write(filepath.Join(root, "a", "a.go"), "package a\n\nimport (\n\t_ \"plant/internal/testdata/evil\"\n\t_ \"plant/internal/.dot\"\n\t_ \"plant/internal/linked\"\n)\n")
	write(filepath.Join(root, "internal", "testdata", "evil", "evil.go"), "package evil\n")
	write(filepath.Join(root, "internal", ".dot", "dot.go"), "package dot\n")
	write(filepath.Join(root, "internal", "data", "testdata", "fixture.json"), "{}\n")
	write(filepath.Join(outside, "linked.go"), "package linked\n")
	if err := os.Symlink(outside, filepath.Join(root, "internal", "linked")); err != nil {
		t.Fatal(err)
	}
	scanned, problems, err := walkProblems(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"internal/testdata", "internal/.dot", "internal/linked is a symbolic link"} {
		found := false
		for _, problem := range problems {
			found = found || strings.HasPrefix(problem, want)
		}
		if !found {
			t.Errorf("the walk does not refuse %s: %v", want, problems)
		}
	}
	for _, problem := range problems {
		if strings.Contains(problem, "internal/data/testdata") {
			t.Errorf("a testdata directory with no Go file is refused: %s", problem)
		}
	}
	missed, err := unscannedPackages(root, scanned)
	if err != nil {
		t.Fatal(err)
	}
	if len(missed) < 2 {
		t.Errorf("go list's cross-check found only %v of the skipped packages", missed)
	}
}

// Nothing in the module reaches a process by a route the scans above cannot
// see: no cgo, net/http/cgi or plugin in any file, test files included, no
// go/build or go/importer outside tests, and no non-Go source.
func TestNoFileInTheModuleReachesAProcessAnotherWay(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	set := token.NewFileSet()
	seen := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && hiddenFromTheWalks(name) {
				return filepath.SkipDir
			}
			return nil
		}
		relative, _ := filepath.Rel(root, path)
		relative = filepath.ToSlash(relative)
		var parsed *ast.File
		if strings.HasSuffix(name, ".go") {
			parsed, err = parser.ParseFile(set, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			seen++
		}
		for _, violation := range moduleWideViolations(relative, parsed) {
			t.Error(violation)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the module: %v", err)
	}
	if seen < 40 {
		t.Fatalf("read only %d Go files, test files included; this is looking at the wrong thing", seen)
	}
}

// The typed scan of internal/process passes on the shipped code.
func TestInternalProcessPassesTheTypedScan(t *testing.T) {
	t.Parallel()
	var files []moduleFile
	for _, file := range parseModule(t) {
		if file.pkg == "internal/process" {
			files = append(files, file)
		}
	}
	for _, violation := range processTypeViolations(files) {
		t.Error(violation)
	}
}

// Round 4's routes: a closure that carries the one call out of Run, files
// that build under a tag the typed scan did not check, and the other ways a
// value made in Run could be left where another package reaches it.
func TestTheTypedProcessScanCatchesEveryRoundFourRoute(t *testing.T) {
	t.Parallel()
	var shipped []moduleFile
	for _, file := range parseModule(t) {
		if file.pkg == "internal/process" {
			shipped = append(shipped, file)
		}
	}
	set := shipped[0].set
	scan := func(t *testing.T, replaced map[string]string, plants map[string]string) []string {
		t.Helper()
		var files []moduleFile
		for _, file := range shipped {
			if source, replace := replaced[file.path]; replace {
				parsed, err := parser.ParseFile(set, file.path, source, parser.ParseComments)
				if err != nil {
					t.Fatalf("parse the replaced %s: %v", file.path, err)
				}
				files = append(files, moduleFile{path: file.path, pkg: file.pkg, file: parsed, set: set})
				continue
			}
			files = append(files, file)
		}
		for name, source := range plants {
			parsed, err := parser.ParseFile(set, name, source, parser.ParseComments)
			if err != nil {
				t.Fatalf("parse the plant %s: %v", name, err)
			}
			files = append(files, moduleFile{path: name, pkg: "internal/process", file: parsed, set: set})
		}
		return processTypeViolations(files)
	}
	expect := func(t *testing.T, violations []string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			found := false
			for _, violation := range violations {
				found = found || strings.Contains(violation, want)
			}
			if !found {
				t.Errorf("the typed scan missed it; it found %q, want one mentioning %q", violations, want)
			}
		}
	}

	t.Run("a closure in execute carries the call out through a package variable", func(t *testing.T) {
		t.Parallel()
		source, err := os.ReadFile(filepath.Join(moduleRoot(t), "internal", "process", "process.go"))
		if err != nil {
			t.Fatal(err)
		}
		const call = "command := exec.CommandContext(running, path, args...)"
		if !strings.Contains(string(source), call) {
			t.Fatalf("process.go no longer has %q, so this plant needs rewriting", call)
		}
		escaped := strings.Replace(string(source), call, `spawn := func(c context.Context, p string, a ...string) *exec.Cmd { return exec.CommandContext(c, p, a...) }
	PlantSpawn = func(p string, a ...string) error {
		c := spawn(context.Background(), p, a...)
		if err := c.Start(); err != nil {
			return err
		}
		return c.Wait()
	}
	command := spawn(running, path, args...)`, 1)
		violations := scan(t, map[string]string{"internal/process/process.go": escaped}, map[string]string{
			"internal/process/plant.go": "package process\nvar PlantSpawn func(path string, args ...string) error\n",
		})
		expect(t, violations, "function literal other than", "package-level variable PlantSpawn", "writes to the package-level variable PlantSpawn")
	})
	plants := []struct {
		name, file, source string
		wants              []string
	}{
		{"a cgo-tagged file", "internal/process/plant.go", "//go:build cgo\n\npackage process\nimport (\"os/exec\"; \"reflect\")\nfunc plantRun() { c := reflect.New(reflect.TypeOf((*exec.Cmd)(nil)).Elem()).Interface().(*exec.Cmd); _ = c.Start() }\n", []string{`built under "//go:build cgo"`, "imports reflect"}},
		{"a linux && cgo file", "internal/process/plant.go", "//go:build linux && cgo\n\npackage process\nimport \"os/exec\"\nfunc plantZero[P interface{ *E }, E any]() P { return P(new(E)) }\nfunc plantRun() { c := plantZero[*exec.Cmd](); _ = c.Start() }\n", []string{"built under", "type parameters"}},
		{"a custom tag", "internal/process/plant.go", "//go:build kpvprod\n\npackage process\nimport \"os/exec\"\nfunc plantCopy(c *exec.Cmd) { d := *c; _ = d.Start() }\n", []string{"built under", "value of type exec.Cmd"}},
		{"a +build line", "internal/process/plant.go", "// +build cgo\n\npackage process\n", []string{"+build line"}},
		{"a GOOS file name", "internal/process/plant_linux.go", "package process\nimport \"os/exec\"\nvar _ = exec.Command\n", []string{"constrained by its name (_linux)", "os/exec.Command"}},
		{"a GOARCH file name", "internal/process/plant_windows_amd64.go", "package process\n", []string{"(_windows)", "(_amd64)"}},
		{"a !unix file", "internal/process/plant.go", "//go:build !unix\n\npackage process\nimport \"unsafe\"\nvar _ = unsafe.Sizeof(0)\n", []string{"imports unsafe"}},
		{"a func-typed package variable", "internal/process/plant.go", "package process\nvar PlantHook func()\n", []string{"package-level variable PlantHook"}},
		{"an any package variable", "internal/process/plant.go", "package process\nvar PlantBox any\n", []string{"package-level variable PlantBox"}},
		{"a write to a package variable", "internal/process/plant.go", "package process\nvar plantCount int\nfunc plantWrite() { plantCount = 2; plantCount++ }\n", []string{"writes to the package-level variable plantCount"}},
		{"the address of a package variable", "internal/process/plant.go", "package process\nvar plantCount int\nfunc plantAddress() *int { return &plantCount }\n", []string{"address of the package-level variable plantCount"}},
		{"a goroutine closure", "internal/process/plant.go", "package process\nfunc plantGo() { go func() {}() }\n", []string{"function literal other than"}},
		{"Start as a method value", "internal/process/plant.go", "package process\nimport \"os/exec\"\nfunc plantValue(c *exec.Cmd) func() error { return c.Start }\n", []string{"Start other than as the callee"}},
		{"Start as a method expression", "internal/process/plant.go", "package process\nimport \"os/exec\"\nvar _ = (*exec.Cmd).Start\n", []string{"Start other than as the callee"}},
		{"Cancel read back", "internal/process/plant.go", "package process\nimport \"os/exec\"\nfunc plantRead(c *exec.Cmd) { f := c.Cancel; _ = f }\n", []string{"reads exec.Cmd's Cancel"}},
	}
	for _, plant := range plants {
		t.Run(plant.name, func(t *testing.T) {
			t.Parallel()
			expect(t, scan(t, nil, map[string]string{plant.file: plant.source}), plant.wants...)
		})
	}
}

// Each route QA's round-2 review found, and the others the typed scan is
// there for, planted next to the shipped files of internal/process (so they
// type check against Run and Program) and fed to the same scan. The module
// wide routes are planted as paths and imports.
func TestTheTypedProcessScanCatchesEveryPlantedRoute(t *testing.T) {
	t.Parallel()
	var shipped []moduleFile
	for _, file := range parseModule(t) {
		if file.pkg == "internal/process" {
			shipped = append(shipped, file)
		}
	}
	set := shipped[0].set
	plants := []struct{ name, source, want string }{
		{"CommandContext as a function value", `import ("context"; "os/exec")
var second = exec.CommandContext
func plantSecond() { _ = second(context.Background(), "/bin/true").Start() }`, "other than as the callee"},
		{"a second CommandContext call", `import ("context"; "os/exec")
func plantSecond() { _ = exec.CommandContext(context.Background(), "/bin/true").Start() }`, "exactly once"},
		{"generic zero value", `import "os/exec"
func plantZero[P interface{ *E }, E any]() P { return P(new(E)) }
func plantRun() { c := plantZero[*exec.Cmd](); _ = c.Start() }`, "type parameters"},
		{"reflect.New", `import ("os/exec"; "reflect")
func plantRun() { c := reflect.New(reflect.TypeOf((*exec.Cmd)(nil)).Elem()).Interface().(*exec.Cmd); _ = c.Start() }`, "imports reflect"},
		{"a dereferenced copy", `import "os/exec"
func plantCopy(c *exec.Cmd) { d := *c; d.Args[0] = "x"; _ = d.Start() }`, "value of type exec.Cmd"},
		{"a copy inside execute's file", `import "os/exec"
func plantCopy(c *exec.Cmd) { _ = c.Start() }`, "outside execute"},
		{"new(exec.Cmd)", `import "os/exec"
func plantNew() { _ = new(exec.Cmd).Start() }`, "with new"},
		{"an exec.Cmd literal", `import "os/exec"
var plant = &exec.Cmd{Path: "/usr/bin/touch"}`, "value of type exec.Cmd"},
		{"Path selected", `import "os/exec"
func plantPath(c *exec.Cmd) { c.Path = "/usr/bin/touch" }`, "selects exec.Cmd's Path"},
		{"Run selected", `import "os/exec"
func plantPath(c *exec.Cmd) { _ = c.Run() }`, "selects exec.Cmd's Run"},
		{"Args replaced", `import "os/exec"
func plantArgs(c *exec.Cmd) { c.Args = []string{"x", "y"} }`, "Args other than as Args"},
		{"an embedding struct", `import "os/exec"
type plantWrap struct{ *exec.Cmd }
func plantEmbed(w plantWrap) { w.Path = "/usr/bin/touch" }`, "selects exec.Cmd's Path"},
		{"exec.Command through an alias", `import ex "os/exec"
var _ = ex.Command`, "os/exec.Command"},
		{"os.StartProcess", `import "os"
var _ = os.StartProcess`, "os.StartProcess"},
		{"os.FindProcess", `import "os"
var _, _ = os.FindProcess(1)`, "os.FindProcess"},
		{"a syscall name off the list", `import "syscall"
var _ = syscall.RawSyscall`, "syscall.RawSyscall"},
		{"unsafe", `import "unsafe"
var _ = unsafe.Sizeof(0)`, "imports unsafe"},
		{"cgo", `import "C"`, "imports C"},
		{"a generic type", `type plantBox[T any] struct{ v T }`, "generic type"},
		{"a generic from the standard library", `import "sync"
var plantOnce = sync.OnceValue(func() int { return 1 })`, "instantiates"},
	}
	for _, plant := range plants {
		t.Run(plant.name, func(t *testing.T) {
			t.Parallel()
			parsed, err := parser.ParseFile(set, "internal/process/plant.go", "package process\n"+plant.source+"\n", parser.ParseComments)
			if err != nil {
				t.Fatalf("parse the plant: %v", err)
			}
			files := append(append([]moduleFile(nil), shipped...), moduleFile{path: "internal/process/plant.go", pkg: "internal/process", file: parsed, set: set})
			violations := processTypeViolations(files)
			for _, violation := range violations {
				if strings.Contains(violation, plant.want) {
					return
				}
			}
			t.Fatalf("the typed scan missed it; it found %q, want one mentioning %q", violations, plant.want)
		})
	}

	for _, plant := range []struct{ path, source, want string }{
		{"internal/version/plant.go", "package version\n// #include <stdlib.h>\nimport \"C\"\n", `"C"`},
		{"internal/version/plant_test.go", "package version\nimport \"C\"\n", `"C"`},
		{"internal/version/plant.go", "package version\nimport \"net/http/cgi\"\n", "net/http/cgi"},
		{"internal/version/plant_test.go", "package version\nimport \"net/http/cgi\"\n", "net/http/cgi"},
		{"internal/version/plant.go", "package version\nimport \"plugin\"\n", "plugin"},
		{"internal/version/plant.go", "package version\nimport \"go/build\"\n", "go/build"},
		{"internal/version/plant.go", "package version\nimport gi \"go/importer\"\n", "go/importer"},
	} {
		parsed, err := parser.ParseFile(token.NewFileSet(), plant.path, plant.source, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", plant.path, err)
		}
		if violations := moduleWideViolations(plant.path, parsed); len(violations) == 0 || !strings.Contains(violations[0], plant.want) {
			t.Errorf("%s importing %s is not refused: %v", plant.path, plant.want, violations)
		}
	}
	for extension := range nonGoSources {
		if len(moduleWideViolations("internal/version/plant"+extension, nil)) == 0 {
			t.Errorf("a %s file is not refused", extension)
		}
	}
	if violations := moduleWideViolations("internal/version/version_test.go", nil); len(violations) != 0 {
		t.Errorf("a test file is refused for being one: %v", violations)
	}
}

// Every production filesystem call in the module is in the one package
// allowed to make one. This is what "all later filesystem code routes through
// this package rather than calling os directly" means in a form that fails
// when it stops being true. The one exception is internal/sourcetest, a
// test-only package the source tests read directories through: the go
// command will not let one package's tests import a package that has only
// _test.go files, so it cannot live in test files, and its own test holds
// that only _test.go files import it.
func TestTheFilesystemIsOnlyReachedFromThePackagesAllowedToReachIt(t *testing.T) {
	t.Parallel()

	// os functions that touch the filesystem. os.Stdout, os.Exit, os.Args and
	// the rest are not filesystem calls and are not listed.
	filesystemCalls := map[string]bool{}
	for _, name := range []string{
		"os.Open", "os.OpenFile", "os.Create", "os.CreateTemp", "os.MkdirTemp",
		"os.ReadFile", "os.WriteFile", "os.ReadDir", "os.Stat", "os.Lstat",
		"os.Readlink", "os.Symlink", "os.Link", "os.Remove", "os.RemoveAll",
		"os.Rename", "os.Mkdir", "os.MkdirAll", "os.Truncate", "os.Chmod",
		"os.Chown", "os.Lchown", "os.Chtimes", "os.Chdir", "os.Getwd",
		"os.OpenRoot", "os.DirFS", "os.CopyFS", "os.NewFile",
		"filepath.Walk", "filepath.WalkDir", "filepath.Glob",
		"filepath.EvalSymlinks", "filepath.Abs",
		"ioutil.ReadFile", "ioutil.WriteFile", "ioutil.ReadDir", "ioutil.TempFile",
	} {
		filesystemCalls[name] = true
	}
	allowed := map[string]string{
		"internal/projectfs":  "is the package every filesystem call is supposed to go through",
		"internal/sourcetest": "reads directories for the source tests and snapshots trees for them; its source_test.go holds that only _test.go files import it, so nothing production reaches a file through it",
		// #32's one exception, stated: RunCompose stats its working
		// directory to refuse a missing or non-directory path before
		// anything starts. The directory deploy hands it is a guard-
		// resolved real path, the stat opens nothing and reads no file,
		// and the exec itself is the kernel's check. No other filesystem
		// call is allowed here: this entry exists for os.Stat in
		// compose.go alone, held further by processObjectAllowlist.
		"internal/process": "stats RunCompose's working directory before starting (#32), and RunProbe's build context and env file the same way (#25); opens nothing, reads no file",
	}

	files := parseModule(t)
	found := map[string]int{}
	names := map[string]bool{}
	for _, file := range files {
		// os, path/filepath and io/ioutil are imported under their own names
		// only (TestNothingInTheAgentCanRunACommand refuses anything else),
		// and a name is resolved through the file's imports, so `o "os"`
		// cannot spell around this. A reference counts, called or not: a
		// function value reaches the filesystem as well as a call does.
		for _, violation := range importNameViolations(file) {
			t.Error(violation)
		}
		imports := resolverOf(file.file)
		ast.Inspect(file.file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			written := imports.name(selector)
			if !filesystemCalls[written] {
				return true
			}
			found[file.pkg]++
			names[written] = true
			if _, mayReachIt := allowed[file.pkg]; !mayReachIt {
				t.Errorf("%s refers to %s; every filesystem call goes through internal/projectfs, because that is where a path is checked against the authorized roots", file.path, written)
			}
			return true
		})
		// io/ioutil is a filesystem package whole, and nothing should be
		// importing it anywhere.
		for _, path := range importsOfFile(t, file) {
			if path == "io/ioutil" {
				t.Errorf("%s imports io/ioutil", file.path)
			}
		}
	}

	// Non-vacuity, both ways: the scan has to be finding calls at all, and it
	// has to be finding them in this package, or the list of names above has
	// gone stale and the test is passing because it recognises nothing.
	total := 0
	for _, count := range found {
		total += count
	}
	if total < 10 {
		t.Fatalf("only %d filesystem calls were recognised in the whole module (%v); the names this test looks for have gone stale", total, found)
	}
	if found["internal/projectfs"] < 4 {
		t.Fatalf("only %d filesystem calls were recognised in internal/projectfs; the names have gone stale", found["internal/projectfs"])
	}
	// Most of this package's filesystem work is not an os call at all: it
	// goes through the *os.Root of the path's own root. os.OpenRoot is where
	// that descriptor comes from, so it is the one name whose absence would
	// mean either the design changed or the matcher stopped matching.
	if !names["os.OpenRoot"] {
		t.Fatalf("os.OpenRoot was not recognised anywhere, so either the roots are no longer held open or this test is matching nothing; recognised %v", names)
	}
	if !names["os.Stat"] {
		t.Fatalf("os.Stat was not recognised anywhere; this test is matching nothing")
	}
	t.Logf("filesystem calls by package: %v", found)
}
