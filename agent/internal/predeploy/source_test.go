// Structural test: which packages this one may use, and which may use
// it. The pre-deploy validation is a check over an opened pipeline
// document: it imports the pipeline validator, the expression parser,
// the connection mapping's errors, the catalog's read-error kinds and the
// parser harness, and the standard library otherwise. It reaches no file,
// process or network package itself: custom code arrives through a reader
// and a parser it is given.

package predeploy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyWhatItChecksWith(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":       true,
		module + "/internal/connectionenv": true,
		module + "/internal/expression":    true,
		module + "/internal/parser":        true,
		module + "/internal/pipeline":      true,
	}
	// Never in a non-test file, whatever the list above says: this
	// package starts no process and picks no parser itself.
	forbidden := map[string]bool{
		module + "/internal/process":      true,
		module + "/internal/pythonparser": true,
		module + "/internal/tsparser":     true,
		module + "/internal/goparser":     true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/predeploy imports %s", path)
		}
		if forbidden[path] {
			t.Errorf("internal/predeploy imports %s; it starts no process and is handed its parsers", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/predeploy imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall", "embed", "net", "net/http", "plugin", "unsafe":
			t.Errorf("internal/predeploy imports %s; validation opens no file, starts nothing and serves nothing", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/predeploy no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestNoOtherPackageImportsThisPackage(t *testing.T) {
	t.Parallel()
	for _, other := range []string{
		"catalog", "channel", "codegen", "connectionenv", "connections", "detect",
		"expression", "generated", "gittrack", "goparser", "httpapi", "importer",
		"manifests", "mapping", "parser", "pipeline", "prereq", "process",
		"projectfs", "pythonparser", "replay", "runtimecontract", "sample",
		"secrets", "sourcetest", "tsparser", "version", "workcopy",
	} {
		if sourcetest.Imports(t, filepath.Join("..", other))[module+"/internal/predeploy"] {
			t.Errorf("internal/%s imports internal/predeploy", other)
		}
	}
	// deploy is the importer: it must import this package, or the list
	// above is only half the rule.
	if !sourcetest.Imports(t, filepath.Join("..", "deploy"))[module+"/internal/predeploy"] {
		t.Error("internal/deploy does not import internal/predeploy, so the validation step is not wired")
	}
}
