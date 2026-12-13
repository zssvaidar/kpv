package python

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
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
  "id": "orders", "language": "python",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid' && total > 0"}},
    {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}},
    {"id": "check", "type": "validate", "configuration": {"rules": [{"field": "customer.total", "fieldType": "number"}], "onInvalid": "deadLetter", "deadLetterTopic": "orders-invalid"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich", "timeoutMs": 1000}, "customCode": {"path": "src/steps.py"}}
  ]
}`

var userFiles = map[string]string{
	"src/steps.py":     "def Enrich(message):\n    return message\n",
	"requirements.txt": "requests==2.32.3\n",
}

// The emitted file set, exactly; CLAUDE.md lists the same.
var wantFiles = []string{
	"generated/__init__.py", "generated/__main__.py", "generated/kafka_adapter.py",
	"generated/kpv-manifest.json", "generated/pipeline.py", "generated/requirements.txt", "generated/runtime.py",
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
	document := strings.Replace(fullPipeline, `"language": "python"`, `"language": "typescript"`, 1)
	document = strings.Replace(document, "src/steps.py", "src/steps.ts", 1)
	p := newProject(t, []byte(document), nil)
	before := sourcetest.Snapshot(t, p.root)
	if _, err := p.generate(parse(t, []byte(document))); err == nil || !strings.Contains(err.Error(), "not python") {
		t.Errorf("a typescript pipeline: %v", err)
	}
	sameSnapshot(t, "the project", before, sourcetest.Snapshot(t, p.root))
	if New().Name() != "python" {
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

func TestRequirementsPinTheClientTheContractNames(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("../../runtimecontract/CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile("`confluent-kafka` ([0-9.]+)").FindSubmatch(page)
	if named == nil {
		t.Fatal("internal/runtimecontract/CLAUDE.md names no confluent-kafka version")
	}
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Path != "requirements.txt" {
			continue
		}
		var requirements []string
		for _, line := range strings.Split(string(file.Content), "\n") {
			if line != "" && !strings.HasPrefix(line, "#") {
				requirements = append(requirements, line)
			}
		}
		if want := "confluent-kafka==" + string(named[1]); !slices.Equal(requirements, []string{want}) {
			t.Errorf("requirements.txt is %q, want exactly %s", requirements, want)
		}
	}
}

// TestEveryEmittedFileParsesAtTheLowestPython runs ast.parse with
// feature_version from runtimecontract.LowestPython over every .py file, and
// holds that the broker-free core imports only the standard library and that
// only the adapter imports confluent_kafka.
func TestEveryEmittedFileParsesAtTheLowestPython(t *testing.T) {
	t.Parallel()
	interpreter := python3(t)
	p := newProject(t, []byte(fullPipeline), userFiles)
	p.generateOK(t, parse(t, []byte(fullPipeline)))
	args := []string{"-I", testdataPath(t, "check.py"), rc.LowestPython}
	for name := range generatedFiles(t, p) {
		if strings.HasSuffix(name, ".py") {
			args = append(args, filepath.Join(p.pipe, filepath.FromSlash(name)))
		}
	}
	result := runPython(t, interpreter, t.TempDir(), nil, args...)
	if result.exitCode != 0 {
		t.Fatalf("check.py exited %d:\n%s", result.exitCode, result.stderr)
	}
	var checked struct {
		Imports map[string][]string `json:"imports"`
		Stdlib  []string            `json:"stdlib"`
	}
	if err := json.Unmarshal(result.stdout, &checked); err != nil {
		t.Fatal(err)
	}
	if len(checked.Imports) != 5 {
		t.Fatalf("checked %d files", len(checked.Imports))
	}
	for path, imports := range checked.Imports {
		name := filepath.Base(path)
		for _, imported := range imports {
			switch {
			case imported == "confluent_kafka":
				if name != "kafka_adapter.py" {
					t.Errorf("%s imports confluent_kafka; only the adapter may", name)
				}
			case imported == ".kafka_adapter":
				if name != "__main__.py" {
					t.Errorf("%s imports the adapter", name)
				}
			case strings.HasPrefix(imported, "."):
			case !slices.Contains(checked.Stdlib, imported):
				t.Errorf("%s imports %s, which is not the standard library", name, imported)
			}
		}
	}
}

// TestTemplatesSpellNoContractLiteral holds that variable names, exit codes,
// the dead-letter headers and the default consumer group reach the emitted
// code only from runtimecontract's constants.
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
			t.Errorf("templates/%s spells a KPV_ name, a kpv- name or an exit code", entry.Name())
		}
	}
	for _, name := range []string{"python.go", "render.go"} {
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
		if file.Path == "pipeline.py" && !strings.Contains(string(file.Content), `"`+rc.DefaultConsumerGroup("orders")+`"`) {
			t.Error("pipeline.py does not carry the default consumer group")
		}
	}
}
