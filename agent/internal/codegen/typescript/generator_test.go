package typescript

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
  "id": "orders", "language": "typescript",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid' && total > 0"}},
    {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}},
    {"id": "check", "type": "validate", "configuration": {"rules": [{"field": "customer.total", "fieldType": "number"}], "onInvalid": "deadLetter", "deadLetterTopic": "orders-invalid"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich", "timeoutMs": 1000}, "customCode": {"path": "src/steps.ts"}}
  ]
}`

var userFiles = map[string]string{
	"src/steps.ts": "import type { Message } from \"../generated/kpv.ts\";\n\nexport function Enrich(message: Message): Message {\n  return message;\n}\n",
	"package.json": "{ \"type\": \"module\", \"private\": true }\n",
}

// The emitted file set, exactly; CLAUDE.md lists the same.
var wantFiles = []string{
	"generated/kafka_adapter.ts", "generated/kpv-manifest.json", "generated/kpv.ts",
	"generated/main.ts", "generated/package-lock.json", "generated/package.json",
	"generated/pipeline.ts", "generated/runtime.ts",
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
	document := strings.Replace(fullPipeline, `"language": "typescript"`, `"language": "python"`, 1)
	document = strings.Replace(document, "src/steps.ts", "src/steps.py", 1)
	p := newProject(t, []byte(document), nil)
	before := sourcetest.Snapshot(t, p.root)
	if _, err := p.generate(parse(t, []byte(document))); err == nil || !strings.Contains(err.Error(), "not typescript") {
		t.Errorf("a python pipeline: %v", err)
	}
	sameSnapshot(t, "the project", before, sourcetest.Snapshot(t, p.root))
	if New().Name() != "typescript" {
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
		// The lockfile is captured static bytes, identical for every
		// pipeline; the byte-equality above is what holds it out of the
		// connection's reach, not a scan of its hashes.
		if file.Path == "package-lock.json" {
			continue
		}
		for _, leak := range []string{"local-dev", "production-cluster", "localhost", "9092"} {
			if strings.Contains(strings.ToLower(string(file.Content)), leak) {
				t.Errorf("%s holds %q", file.Path, leak)
			}
		}
	}
}

// TestPackageAndLockfilePinTheClientTheContractNames holds, from the emitted
// bytes alone and with no network, that package.json declares the exact
// client version #89's page names (which is KafkaJavascriptVersion) and that
// the captured package-lock.json (lockfile version 3, integrity present)
// agrees with it.
func TestPackageAndLockfilePinTheClientTheContractNames(t *testing.T) {
	t.Parallel()
	page, err := os.ReadFile("../../runtimecontract/CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile("`@confluentinc/kafka-javascript` ([0-9.]+)").FindSubmatch(page)
	if named == nil {
		t.Fatal("internal/runtimecontract/CLAUDE.md names no kafka-javascript version")
	}
	if string(named[1]) != KafkaJavascriptVersion {
		t.Fatalf("KafkaJavascriptVersion is %s, the contract page names %s", KafkaJavascriptVersion, named[1])
	}
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string][]byte{}
	for _, file := range files {
		byPath[file.Path] = file.Content
	}
	var pkg struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(byPath["package.json"], &pkg); err != nil {
		t.Fatal(err)
	}
	wantDeps := map[string]string{"@confluentinc/kafka-javascript": KafkaJavascriptVersion}
	if len(pkg.Dependencies) != 1 || pkg.Dependencies["@confluentinc/kafka-javascript"] != KafkaJavascriptVersion {
		t.Errorf("package.json dependencies are %v, want exactly %v", pkg.Dependencies, wantDeps)
	}
	var lock struct {
		LockfileVersion int `json:"lockfileVersion"`
		Packages        map[string]struct {
			Version      string            `json:"version"`
			Integrity    string            `json:"integrity"`
			Dependencies map[string]string `json:"dependencies"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(byPath["package-lock.json"], &lock); err != nil {
		t.Fatal(err)
	}
	if lock.LockfileVersion != 3 {
		t.Errorf("package-lock.json lockfileVersion is %d, want 3", lock.LockfileVersion)
	}
	root := lock.Packages[""]
	if root.Dependencies["@confluentinc/kafka-javascript"] != KafkaJavascriptVersion {
		t.Errorf("the lockfile root dependencies are %v, want %v", root.Dependencies, wantDeps)
	}
	entry, ok := lock.Packages["node_modules/@confluentinc/kafka-javascript"]
	if !ok {
		t.Fatal("package-lock.json has no entry for the client")
	}
	if entry.Version != KafkaJavascriptVersion {
		t.Errorf("the lockfile's client version is %s, want %s", entry.Version, KafkaJavascriptVersion)
	}
	if entry.Integrity == "" {
		t.Error("the lockfile's client entry has no integrity hash")
	}
}

// importSpecifiers is every module specifier a .ts file names, statically
// or through a dynamic import.
var importSpecifiers = regexp.MustCompile(`(?:from|import)\s*\(?\s*["']([^"']+)["']`)

// TestEmittedFilesImportAsTheContractSays holds the module stringency #89
// sets and #18 repeats: the broker-free core imports only node: built-ins
// (and its own generated modules, always with a .ts extension), and the
// Kafka client is imported only by the adapter. The core also actually
// loads on this machine's node, type stripping and all.
func TestEmittedFilesImportAsTheContractSays(t *testing.T) {
	t.Parallel()
	files, err := New().Generate(parse(t, []byte(fullPipeline)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if !strings.HasSuffix(file.Path, ".ts") {
			continue
		}
		for _, match := range importSpecifiers.FindAllSubmatch(file.Content, -1) {
			specifier := string(match[1])
			switch {
			case strings.HasPrefix(specifier, "./"):
				if !strings.HasSuffix(specifier, ".ts") {
					t.Errorf("%s imports %q without its .ts extension", file.Path, specifier)
				}
			case specifier == "@confluentinc/kafka-javascript":
				if file.Path != "kafka_adapter.ts" {
					t.Errorf("%s imports the Kafka client; only kafka_adapter.ts may", file.Path)
				}
			case strings.HasPrefix(specifier, "node:"):
			default:
				t.Errorf("%s imports %q, which is neither a node: built-in nor a generated module", file.Path, specifier)
			}
		}
		if file.Path == "kpv.ts" {
			if found := importSpecifiers.Find(file.Content); found != nil {
				t.Errorf("kpv.ts imports %q; it holds only types and imports nothing", found)
			}
		}
	}
}

func TestEmittedCoreRunsOnNodeTypeStripping(t *testing.T) {
	t.Parallel()
	node := nodeBinary(t)
	p := newProject(t, []byte(fullPipeline), userFiles)
	p.generateOK(t, parse(t, []byte(fullPipeline)))
	args := []string{testdataPath(t, "check.mjs")}
	for _, name := range []string{"kpv.ts", "runtime.ts", "pipeline.ts"} {
		args = append(args, filepath.Join(p.pipe, "generated", name))
	}
	result := runNode(t, node, t.TempDir(), nil, args...)
	if result.exitCode != 0 || string(result.stdout) != "ok\n" {
		t.Fatalf("check.mjs exited %d:\n%s\n%s", result.exitCode, result.stdout, result.stderr)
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
	for _, name := range []string{"typescript.go", "render.go"} {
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
		if file.Path == "pipeline.ts" && !strings.Contains(string(file.Content), `"`+rc.DefaultConsumerGroup("orders")+`"`) {
			t.Error("pipeline.ts does not carry the default consumer group")
		}
	}
}
