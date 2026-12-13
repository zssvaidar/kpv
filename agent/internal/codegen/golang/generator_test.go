package golang

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// fullPipeline has every step type and custom code, so every template is
// exercised.
const fullPipeline = `{
  "id": "orders", "language": "go",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid' && total > 0"}},
    {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}},
    {"id": "check", "type": "validate", "configuration": {"rules": [{"field": "customer.total", "fieldType": "number"}], "onInvalid": "deadLetter", "deadLetterTopic": "orders-invalid"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich", "timeoutMs": 1000}, "customCode": {"path": "src/steps.go"}}
  ]
}`

const noCustomPipeline = `{
  "id": "orders", "language": "go",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}
  ]
}`

var userFiles = map[string]string{
	"src/steps.go": "package src\n\nimport (\n\t\"context\"\n\n\t\"kpv.local/runtime/kpv\"\n)\n\nfunc Enrich(ctx context.Context, m *kpv.Message) (*kpv.Message, error) {\n\treturn m, nil\n}\n",
	"go.mod":       "module kpv.local/user\n\ngo 1.27.3\n",
}

// The emitted file set, exactly; CLAUDE.md lists the same.
var wantFiles = []string{
	"generated/adapter/adapter.go", "generated/go.mod", "generated/go.sum", "generated/go.work",
	"generated/kpv-manifest.json", "generated/kpv/config.go", "generated/kpv/expr.go",
	"generated/kpv/kpv.go", "generated/kpv/run.go", "generated/main.go", "generated/pipeline/pipeline.go",
}

func generatedFiles(t *testing.T, p *project) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(filepath.Join(p.pipe, codegen.GeneratedDir), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, _ := filepath.Rel(p.pipe, path)
		data, err := os.ReadFile(path)
		out[filepath.ToSlash(relative)] = data
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestARunWritesExactlyTheFileSetAndTouchesNothingElse(t *testing.T) {
	t.Parallel()
	p := newProject(t, []byte(fullPipeline), userFiles)
	before := p.outside(t)
	model := parse(t, []byte(fullPipeline))
	report := p.generateOK(t, model)
	for _, file := range report.Files {
		if file.Status != codegen.StatusWritten {
			t.Errorf("first run: %s is %s", file.Path, file.Status)
		}
	}
	if len(report.Files) != len(emitted) {
		t.Errorf("first run reports %d files, want %d", len(report.Files), len(emitted))
	}
	if got := keys(generatedFiles(t, p)); !slices.Equal(got, wantFiles) {
		t.Errorf("generated/ holds %v, want %v", got, wantFiles)
	}
	sameSnapshot(t, "everything outside generated/", before, p.outside(t))

	again := p.generateOK(t, parse(t, []byte(fullPipeline)))
	for _, file := range again.Files {
		if file.Status != codegen.StatusUnchanged {
			t.Errorf("second run: %s is %s", file.Path, file.Status)
		}
	}
	sameSnapshot(t, "everything outside generated/", before, p.outside(t))
}

func TestAnotherLanguageIsAnErrorAndNothingIsWritten(t *testing.T) {
	t.Parallel()
	document := strings.Replace(fullPipeline, `"language": "go"`, `"language": "python"`, 1)
	document = strings.Replace(document, "src/steps.go", "src/steps.py", 1)
	p := newProject(t, []byte(document), nil)
	before := sourcetest.Snapshot(t, p.root)
	if _, err := p.generate(parse(t, []byte(document))); err == nil || !strings.Contains(err.Error(), "not go") {
		t.Errorf("a python pipeline: %v", err)
	}
	sameSnapshot(t, "the project", before, sourcetest.Snapshot(t, p.root))
	if New().Name() != "go" {
		t.Errorf("Name is %q", New().Name())
	}
}

func TestTheConnectionReachesNoGeneratedByte(t *testing.T) {
	t.Parallel()
	model := parse(t, []byte(fullPipeline))
	without := parse(t, []byte(strings.ReplaceAll(fullPipeline, `, "connection": "local-dev"`, "")))
	other := parse(t, []byte(strings.ReplaceAll(fullPipeline, `"local-dev"`, `"production-cluster"`)))
	files, err := New().Generate(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*pipeline.Pipeline{without, other} {
		got, err := New().Generate(m)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(files) {
			t.Fatal("a different file set")
		}
		for i := range got {
			if got[i].Path != files[i].Path || !bytes.Equal(got[i].Content, files[i].Content) {
				t.Errorf("changing only the connection changes %s", got[i].Path)
			}
		}
	}
	for _, file := range files {
		for _, leak := range []string{"local-dev", "production-cluster", "localhost", "9092"} {
			if strings.Contains(strings.ToLower(string(file.Content)), leak) {
				t.Errorf("%s holds %q", file.Path, leak)
			}
		}
	}
}

// TestGoModNamesOnlyTheClientTheContractNames holds generated/go.mod: its
// go directive is agent/go.mod's, its one direct require is the franz-go
// version the contract page names, and its indirect requires are the
// client's own.
func TestGoModNamesOnlyTheClientTheContractNames(t *testing.T) {
	t.Parallel()
	agentMod, err := os.ReadFile("../../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	goDirective := regexp.MustCompile(`(?m)^go (\S+)$`).FindSubmatch(agentMod)
	if goDirective == nil {
		t.Fatal("agent/go.mod names no go directive")
	}
	page, err := os.ReadFile("../../runtimecontract/CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile("`github.com/twmb/franz-go` (v[0-9.]+)").FindSubmatch(page)
	if named == nil {
		t.Fatal("internal/runtimecontract/CLAUDE.md names no franz-go version")
	}
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Path != "go.mod" {
			continue
		}
		text := string(file.Content)
		if !strings.Contains(text, "module kpv.local/runtime") {
			t.Errorf("go.mod is %q", text)
		}
		if !strings.Contains(text, "\ngo "+string(goDirective[1])+"\n") {
			t.Errorf("go.mod's go directive is not agent/go.mod's %s: %q", goDirective[1], text)
		}
		var direct []string
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "require github.com/twmb/franz-go ") {
				direct = append(direct, line)
			}
		}
		if want := "require github.com/twmb/franz-go " + string(named[1]); !slices.Equal(direct, []string{want}) {
			t.Errorf("go.mod's direct requires are %v, want exactly %q", direct, want)
		}
	}
}

// TestGoWorkJoinsTheUserModuleExactlyWhenCustomCode holds go.work's
// conditional shape for both pipeline shapes.
func TestGoWorkJoinsTheUserModuleExactlyWhenCustomCode(t *testing.T) {
	t.Parallel()
	for name, document := range map[string]string{"no custom code": noCustomPipeline, "with custom code": fullPipeline} {
		files, err := New().Generate(parse(t, []byte(document)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if file.Path != "go.work" {
				continue
			}
			usesParent := false
			usesSelf := false
			for _, line := range strings.Split(string(file.Content), "\n") {
				switch strings.TrimSpace(line) {
				case "use ..":
					usesParent = true
				case "use .":
					usesSelf = true
				}
			}
			wantParent := name == "with custom code"
			if !usesSelf || usesParent != wantParent {
				t.Errorf("%s: go.work uses .=%v ..=%v, want ..=%v;:\n%s", name, usesSelf, usesParent, wantParent, file.Content)
			}
		}
	}
}

// TestEveryEmittedGoFileIsGofmtClean holds that format.Source is
// idempotent on every emitted .go file, with no toolchain.
func TestEveryEmittedGoFileIsGofmtClean(t *testing.T) {
	t.Parallel()
	for name, document := range map[string]string{"full": fullPipeline, "no custom code": noCustomPipeline} {
		files, err := New().Generate(parse(t, []byte(document)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if !strings.HasSuffix(file.Path, ".go") {
				continue
			}
			formatted, err := format.Source(file.Content)
			if err != nil {
				t.Fatalf("%s %s: %v", name, file.Path, err)
			}
			if !bytes.Equal(formatted, file.Content) {
				t.Errorf("%s %s is not gofmt-clean:\n%s", name, file.Path, formatted)
			}
		}
	}
}

// TestOnlyTheAdapterImportsTheClient holds that the broker-free core
// imports only the standard library and only the adapter imports
// franz-go.
func TestOnlyTheAdapterImportsTheClient(t *testing.T) {
	t.Parallel()
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Path, ".go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file.Path, file.Content, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%s: %v", file.Path, err)
		}
		for _, spec := range parsed.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			isFranz := imported == "github.com/twmb/franz-go" || strings.HasPrefix(imported, "github.com/twmb/franz-go/")
			switch {
			case isFranz && file.Path != "adapter/adapter.go":
				t.Errorf("%s imports %s; only the adapter may import the client", file.Path, imported)
			case strings.HasPrefix(file.Path, "kpv/") && strings.Contains(strings.SplitN(imported, "/", 2)[0], "."):
				t.Errorf("%s imports %s, which is not the standard library", file.Path, imported)
			}
		}
	}
}

// TestTemplatesSpellNoContractLiteral holds that variable names, exit
// codes, the dead-letter headers and the default consumer group reach the
// emitted code only from runtimecontract's constants.
func TestTemplatesSpellNoContractLiteral(t *testing.T) {
	t.Parallel()
	entries, err := templateFiles.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	exitCodes := regexp.MustCompile(`\b(69|70|78)\b`)
	for _, entry := range entries {
		data, err := templateFiles.ReadFile("templates/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if strings.Contains(text, rc.ReservedPrefix) || strings.Contains(text, "kpv-") || exitCodes.MatchString(text) {
			t.Errorf("templates/%s spells a reserved-prefix name, a kpv- name or an exit code", entry.Name())
		}
	}
	for _, name := range []string{"golang.go", "render.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"`+rc.ReservedPrefix) || strings.Contains(string(data), `"kpv-`) {
			t.Errorf("%s spells a contract name", name)
		}
	}
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Path == "pipeline/pipeline.go" && !strings.Contains(string(file.Content), strconv.Quote(rc.DefaultConsumerGroup("orders"))) {
			t.Error("pipeline/pipeline.go does not carry the default consumer group")
		}
	}
}
