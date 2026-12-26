// Structural tests: which packages this one may use, and the two claims a
// behavioural test cannot see from its own call sites: only the env-file
// writer reveals a credential, and every Docker call is a probe entry point.

package probe

import (
	"go/ast"
	"os"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyItsServices(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/connectionenv":   true,
		module + "/internal/connections":     true,
		module + "/internal/prereq":          true,
		module + "/internal/process":         true,
		module + "/internal/projectfs":       true,
		module + "/internal/runtimecontract": true,
		module + "/internal/secrets":         true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/probe imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/probe imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall":
			t.Errorf("internal/probe imports %s; it reaches files only through projectfs and processes only through internal/process", path)
		case "net/http":
			t.Errorf("internal/probe imports %s; its only network use is hostreach.go's TCP dial to the stored bootstrap addresses", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/probe no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
	if !found["embed"] {
		t.Error("internal/probe no longer embeds the Dockerfile and script, so this test is looking at the wrong thing")
	}
}

// TestOnlyHostReachUsesTheNetworkAndOnlyItsDialer: the one network call this
// package makes from the host is hostreach.go's net.Dialer, to the stored
// bootstrap addresses. No other file may import net, and hostreach.go may
// not listen, look a name up or dial any other way.
func TestOnlyHostReachUsesTheNetworkAndOnlyItsDialer(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.Files(t, ".")
	dialers := 0
	for name, file := range files {
		for _, spec := range file.Imports {
			if strings.Trim(spec.Path.Value, "`\"") != "net" {
				continue
			}
			if name != "hostreach.go" {
				t.Errorf("%s imports net; only hostreach.go may, for its net.Dialer", name)
			}
			if spec.Name != nil {
				t.Errorf("%s imports net as %s; it may not be renamed", name, spec.Name.Name)
			}
		}
		if name != "hostreach.go" {
			continue
		}
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if ident, ok := selector.X.(*ast.Ident); ok && ident.Name == "net" {
				if selector.Sel.Name == "Dialer" {
					dialers++
				} else {
					t.Errorf("hostreach.go uses net.%s; it may use net.Dialer alone", selector.Sel.Name)
				}
			}
			return true
		})
	}
	if dialers == 0 {
		t.Fatal("hostreach.go names no net.Dialer, so this test is looking at the wrong thing")
	}
}

// revealIn answers the function a `.Reveal()` call is written in, or "" when
// it is not inside one.
func revealIn(file *ast.File) []string {
	var found []string
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if !ok || function.Body == nil {
			continue
		}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if ok && selector.Sel.Name == "Reveal" {
				found = append(found, function.Name.Name)
			}
			return true
		})
	}
	return found
}

// TestOnlyTheEnvFileWriterRevealsACredential is #23's rule at this package's
// seam: the env-file body is the one place a Secret's bytes are read, and no
// other code path can turn one into a result, a log line or an argument.
func TestOnlyTheEnvFileWriterRevealsACredential(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.Files(t, ".")
	var revealed []string
	for name, file := range files {
		for _, function := range revealIn(file) {
			revealed = append(revealed, name+":"+function)
		}
	}
	if len(revealed) != 1 || revealed[0] != "probe.go:envBytes" {
		t.Fatalf("Reveal is called in %v, want probe.go:envBytes alone", revealed)
	}
}

// processCalls is every selector call on the process package in file.
func processCalls(file *ast.File) []string {
	var found []string
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := selector.X.(*ast.Ident)
		if ok && ident.Name == "process" {
			found = append(found, selector.Sel.Name)
		}
		return true
	})
	return found
}

// TestThisPackageStartsOnlyTheProbeEntries: the four probe calls are the only
// process entry points this package may name, and RunProbe is the only way
// any of them starts. A future change that reaches Run, RunCompose or ForTest
// fails here rather than in review.
func TestThisPackageStartsOnlyTheProbeEntries(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.Files(t, ".")
	calls := 0
	for name, file := range files {
		for _, call := range processCalls(file) {
			switch call {
			case "RunProbe":
				calls++
			case "KindOf":
				// A kind is process's, not a second entry point.
			default:
				t.Errorf("%s calls process.%s; internal/probe starts Docker only through RunProbe", name, call)
			}
		}
	}
	if calls == 0 {
		t.Fatal("no process.RunProbe call was found, so this test is matching nothing")
	}
}

// TestTheProbeImageUsesThePinnedBaseAndClient: the Dockerfile is the one
// place the probe's runtime comes from, and it is #20's Python base by digest
// with #89's client version. A changed base or client must be a reviewed
// change here, not a drift from the runtime.
func TestTheProbeImageUsesThePinnedBaseAndClient(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(dockerfileName)
	if err != nil {
		t.Fatal(err)
	}
	dockerfile := string(raw)
	for _, want := range []string{
		"FROM python:3.10.22-slim-bookworm@sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370",
		"pip install --no-cache-dir confluent-kafka==2.16.2",
	} {
		if !strings.Contains(dockerfile, want) {
			t.Errorf("the probe Dockerfile does not hold %q", want)
		}
	}
	script, err := os.ReadFile(scriptName)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"from confluent_kafka import", "from confluent_kafka.admin import"} {
		if !strings.Contains(string(script), want) {
			t.Errorf("the probe script does not hold %q", want)
		}
	}
}
