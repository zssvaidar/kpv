package image

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	codegentypescript "github.com/zssvaidar/kpv/agent/internal/codegen/typescript"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// One pipeline document per language, through pipeline.Parse below. They
// carry a custom-code step so the runtime beside the image generator is
// exercised as it is in the other generators' tests.
var languageDocuments = map[string]string{
	"python": `{
  "id": "orders", "language": "python",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich"}, "customCode": {"path": "src/steps.py"}}
  ]
}`,
	"typescript": `{
  "id": "orders", "language": "typescript",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich"}, "customCode": {"path": "src/steps.ts"}}
  ]
}`,
	"go": `{
  "id": "orders", "language": "go",
  "source": {"id": "in", "type": "kafkaSource", "topic": "orders", "connection": "local-dev"},
  "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"},
  "runtimeConfiguration": {"networkMode": "docker"},
  "processingSteps": [
    {"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}},
    {"id": "enrich", "type": "customCode", "configuration": {"entrypoint": "Enrich"}, "customCode": {"path": "src/steps.go"}}
  ]
}`,
}

var languageUserFiles = map[string]map[string]string{
	"python": {
		"src/steps.py":     "def Enrich(message):\n    return message\n",
		"requirements.txt": "requests==2.32.3\n",
	},
	"typescript": {
		"src/steps.ts": "export function Enrich(message: unknown): unknown {\n  return message;\n}\n",
		"package.json": "{ \"type\": \"module\", \"private\": true }\n",
	},
	"go": {
		"src/steps.go": "package src\n\nimport (\n\t\"context\"\n\n\t\"kpv.local/runtime/kpv\"\n)\n\nfunc Enrich(ctx context.Context, m *kpv.Message) (*kpv.Message, error) {\n\treturn m, nil\n}\n",
		"go.mod":       "module kpv.local/user\n\ngo 1.27.3\n",
	},
}

func runtimeGenerator(language string) codegen.Generator {
	switch language {
	case "python":
		return codegenpython.New()
	case "typescript":
		return codegentypescript.New()
	default:
		return codegengolang.New()
	}
}

// generateFor returns the emitted files for a language's document.
func generateFor(t *testing.T, language string) map[string][]byte {
	t.Helper()
	files, err := New().Generate(parse(t, []byte(languageDocuments[language])))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, file := range files {
		out[file.Path] = file.Content
	}
	return out
}

func TestEmittedSetAndName(t *testing.T) {
	t.Parallel()
	if New().Name() != "image" {
		t.Errorf("Name is %q, want image", New().Name())
	}
	for language := range languageDocuments {
		files, err := New().Generate(parse(t, []byte(languageDocuments[language])))
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, file := range files {
			paths = append(paths, file.Path)
		}
		if !slices.Equal(paths, []string{"Dockerfile", "Dockerfile.dockerignore"}) {
			t.Errorf("%s: emits %v, want exactly Dockerfile and Dockerfile.dockerignore", language, paths)
		}
	}
}

// Byte-identity per language is the defining property: changing the id,
// topics, steps and connections changes no byte.
func TestByteIdenticalAcrossModelsOfOneLanguage(t *testing.T) {
	t.Parallel()
	for language, document := range languageDocuments {
		base := generateFor(t, language)
		variant := strings.ReplaceAll(document, `"orders"`, `"billing"`)
		variant = strings.ReplaceAll(variant, `"orders-out"`, `"billing-out"`)
		variant = strings.ReplaceAll(variant, `"local-dev"`, `"production-cluster"`)
		variant = strings.ReplaceAll(variant, `status == 'paid'`, `status == 'shipped' && total > 0`)
		other, err := New().Generate(parse(t, []byte(variant)))
		if err != nil {
			t.Fatal(err)
		}
		if len(other) != len(base) {
			t.Fatalf("%s: a different file set", language)
		}
		for _, file := range other {
			if !bytes.Equal(file.Content, base[file.Path]) {
				t.Errorf("%s: changing id/topics/steps/connections changes %s", language, file.Path)
			}
			for _, leak := range []string{"billing", "production-cluster"} {
				if strings.Contains(string(file.Content), leak) {
					t.Errorf("%s %s holds the model-specific %q", language, file.Path, leak)
				}
			}
		}
	}
}

func TestUnknownLanguageErrors(t *testing.T) {
	t.Parallel()
	files, err := New().Generate(&pipeline.Pipeline{Language: "rust"})
	if err == nil || !strings.Contains(err.Error(), `"rust"`) {
		t.Errorf("language rust: files %v err %v, want an error naming it", files, err)
	}
	if files != nil {
		t.Errorf("language rust: files %v, want nil", files)
	}
}

// Through pipeline.Parse and codegen.Run beside the real runtime generator,
// for one fixture per language: both files written, unchanged the second
// time, and nothing outside generated/ changed, the user's manifest and src/
// files included.
func TestRunBesideTheRuntimeGeneratorsWritesExactlyTheImageFilesAndTouchesNothingElse(t *testing.T) {
	t.Parallel()
	for language, document := range languageDocuments {
		t.Run(language, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, []byte(document), languageUserFiles[language])
			before := p.outside(t)
			generators := []codegen.Generator{runtimeGenerator(language), New()}
			report := p.runOK(t, parse(t, []byte(document)), generators...)
			for _, path := range []string{"Dockerfile", "Dockerfile.dockerignore"} {
				found := false
				for _, file := range report.Files {
					if file.Path == path {
						found = true
						if file.Status != codegen.StatusWritten {
							t.Errorf("first run: %s is %s, want written", path, file.Status)
						}
					}
				}
				if !found {
					t.Errorf("first run does not report %s: %+v", path, report.Files)
				}
				data, err := os.ReadFile(filepath.Join(p.pipe, "generated", path))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(data, generateFor(t, language)[path]) {
					t.Errorf("%s on disk differs from Generate's bytes", path)
				}
			}
			sameSnapshot(t, "everything outside generated/", before, p.outside(t))

			again := p.runOK(t, parse(t, []byte(document)), generators...)
			for _, file := range again.Files {
				if file.Status != codegen.StatusUnchanged {
					t.Errorf("second run: %s is %s, want unchanged", file.Path, file.Status)
				}
			}
			sameSnapshot(t, "everything outside generated/", before, p.outside(t))
		})
	}
}

// The schema's own valid fixtures, through pipeline.Parse and codegen.Run
// with the image generator alone (their Go fixture's custom code is the
// runtime generator's refusal to judge, not the image's).
func TestSchemaFixturesGenerateAnImage(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "schema", "fixtures", "pipelines.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixtures struct {
		Valid []struct {
			Name     string          `json:"name"`
			Pipeline json.RawMessage `json:"pipeline"`
		} `json:"valid"`
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, fixture := range fixtures.Valid {
		model := parse(t, fixture.Pipeline)
		seen[string(model.Language)] = true
		p := newProject(t, fixture.Pipeline, nil)
		before := p.outside(t)
		report := p.runOK(t, model, New())
		if len(report.Files) != 2 {
			t.Errorf("%s: %d files, want the two image files", fixture.Name, len(report.Files))
		}
		sameSnapshot(t, fixture.Name+" outside generated/", before, p.outside(t))
	}
	for _, language := range []string{"python", "typescript", "go"} {
		if !seen[language] {
			t.Errorf("no schema fixture with language %s", language)
		}
	}
}

// A run whose generator errors writes nothing.
func TestRunWithUnknownLanguageWritesNothing(t *testing.T) {
	t.Parallel()
	document := languageDocuments["python"]
	p := newProject(t, []byte(document), languageUserFiles["python"])
	before := sourcetest.Snapshot(t, p.root)
	model := parse(t, []byte(document))
	model.Language = "rust"
	report, err := p.runGenerators(t, model, New())
	if err == nil {
		t.Fatalf("run with an unknown language: report %+v, want an error", report)
	}
	var problem *codegen.Error
	if !errors.As(err, &problem) || problem.Problem.Kind != codegen.ProblemGeneratorFailed || problem.Problem.Generator != "image" {
		t.Errorf("run: err %v, want generatorFailed from image", err)
	}
	sameSnapshot(t, "the whole project", before, sourcetest.Snapshot(t, p.root))
}

// A fake second generator emitting Dockerfile is refused as a duplicate
// through Run, and nothing is written.
func TestDuplicateDockerfileEmitterIsRefusedThroughRun(t *testing.T) {
	t.Parallel()
	document := languageDocuments["python"]
	p := newProject(t, []byte(document), languageUserFiles["python"])
	before := sourcetest.Snapshot(t, p.root)
	fake := codegen.GeneratorFunc("fake-second", func(*pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{{Path: "Dockerfile", Content: []byte("# mine\n")}}, nil
	})
	report, err := p.runGenerators(t, parse(t, []byte(document)), New(), fake)
	if err == nil {
		t.Fatalf("run with two Dockerfile emitters: report %+v, want a duplicate refusal", report)
	}
	sameProblem := false
	for _, file := range report.Files {
		if file.Path == "Dockerfile" && file.Reason == codegen.ReasonDuplicate {
			sameProblem = true
		}
	}
	if !sameProblem {
		t.Errorf("report holds no duplicate refusal for Dockerfile: %+v (err %v)", report.Files, err)
	}
	sameSnapshot(t, "the whole project", before, sourcetest.Snapshot(t, p.root))
}

// --- Text-level proofs, no Docker needed ---

var fromLine = regexp.MustCompile(`^FROM\s+(\S+)@sha256:([0-9a-f]{64})(?:\s+AS\s+(\S+))?\s*$`)

// stages splits a Dockerfile into its stages' FROM refs and bodies.
func stages(t *testing.T, dockerfile string) [][2]string {
	t.Helper()
	var out [][2]string
	var body strings.Builder
	flush := func() {
		if len(out) > 0 {
			out[len(out)-1][1] = body.String()
		}
	}
	for _, line := range strings.Split(dockerfile, "\n") {
		if strings.HasPrefix(line, "FROM ") {
			flush()
			body.Reset()
			out = append(out, [2]string{line, ""})
			continue
		}
		body.WriteString(line + "\n")
	}
	flush()
	return out
}

func tagOf(t *testing.T, language string) map[string]string {
	t.Helper()
	tags := map[string]string{}
	for _, stage := range stages(t, string(generateFor(t, language)["Dockerfile"])) {
		match := fromLine.FindStringSubmatch(strings.TrimSpace(stage[0]))
		if match == nil {
			t.Fatalf("%s: FROM line %q is not an exact tag plus sha256 digest", language, stage[0])
		}
		ref := match[1]
		colon := strings.LastIndex(ref, ":")
		if colon < 0 {
			t.Fatalf("%s: FROM %q has no tag", language, ref)
		}
		tags[ref[:colon]] = ref[colon+1:]
		if ref[colon+1:] == "latest" {
			t.Errorf("%s: FROM %q says latest", language, ref)
		}
	}
	return tags
}

func TestEveryFromIsExactTagPlusDigestNeverLatest(t *testing.T) {
	t.Parallel()
	for language := range languageDocuments {
		dockerfile := string(generateFor(t, language)["Dockerfile"])
		if strings.Contains(dockerfile, "latest") {
			t.Errorf("%s: Dockerfile says latest", language)
		}
		for _, line := range strings.Split(dockerfile, "\n") {
			if strings.HasPrefix(line, "FROM ") && fromLine.FindStringSubmatch(line) == nil {
				t.Errorf("%s: FROM line %q is not exact tag plus digest", language, line)
			}
		}
	}
}

// The language version in each tag is the one #89 states, read here from
// runtimecontract.LowestPython, .nvmrc and agent/go.mod.
func TestTagsAgreeWithLowestPythonNvmrcAndGoMod(t *testing.T) {
	t.Parallel()
	pythonTags := tagOf(t, "python")
	if tag, ok := pythonTags["python"]; !ok || !strings.HasPrefix(tag, rc.LowestPython+".") {
		t.Errorf("python tag %q does not carry LowestPython %s", tag, rc.LowestPython)
	}
	nvmrc, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".nvmrc"))
	if err != nil {
		t.Fatal(err)
	}
	major := strings.SplitN(strings.TrimSpace(string(nvmrc)), ".", 2)[0]
	nodeTags := tagOf(t, "typescript")
	if tag, ok := nodeTags["node"]; !ok || !strings.HasPrefix(tag, major+".") {
		t.Errorf("node tag %q does not carry the .nvmrc major %s (from %q)", tag, major, nvmrc)
	}
	gomod, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var goDirective string
	for _, line := range strings.Split(string(gomod), "\n") {
		if strings.HasPrefix(line, "go ") {
			goDirective = strings.TrimSpace(strings.TrimPrefix(line, "go "))
		}
	}
	if goDirective == "" {
		t.Fatal("agent/go.mod has no go directive")
	}
	goTags := tagOf(t, "go")
	if tag, ok := goTags["golang"]; !ok || !strings.HasPrefix(tag, goDirective+"-") {
		t.Errorf("golang tag %q does not carry agent/go.mod's go directive %s", tag, goDirective)
	}
}

func TestCmdIsExecFormStartCommandPerLanguage(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"python":     {"python3", "-m", "generated"},
		"typescript": {"node", "generated/main.ts"},
		"go":         {"/kpv-runtime"},
	}
	for language, command := range want {
		dockerfile := string(generateFor(t, language)["Dockerfile"])
		var cmds []string
		for _, line := range strings.Split(dockerfile, "\n") {
			if strings.HasPrefix(line, "CMD ") || strings.HasPrefix(line, "ENTRYPOINT ") {
				cmds = append(cmds, line)
			}
		}
		if len(cmds) != 1 {
			t.Fatalf("%s: %d CMD/ENTRYPOINT lines, want one exec-form", language, len(cmds))
		}
		payload := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(cmds[0], "CMD "), "ENTRYPOINT "))
		var got []string
		if err := json.Unmarshal([]byte(payload), &got); err != nil {
			t.Errorf("%s: %s is not a JSON array: %v", language, cmds[0], err)
			continue
		}
		if !slices.Equal(got, command) {
			t.Errorf("%s: CMD %v, want %v", language, got, command)
		}
		final := stages(t, dockerfile)
		if !strings.Contains(final[len(final)-1][1], cmds[0]) {
			t.Errorf("%s: the start command is not in the final stage", language)
		}
	}
	if goFile := string(generateFor(t, "go")["Dockerfile"]); !strings.Contains(goFile, "go build -C generated -o /out/kpv-runtime") {
		t.Errorf("go Dockerfile does not build the binary in the build stage with go build -C generated")
	}
}

// No ARG, ENV or LABEL names a variable of the contract's table or any
// credential-shaped name; no secret mount; no step copies the credential
// file; no template spells a contract variable at all.
func TestNoCredentialBearingInstruction(t *testing.T) {
	t.Parallel()
	for language := range languageDocuments {
		dockerfile := string(generateFor(t, language)["Dockerfile"])
		for _, needle := range []string{"KPV_", "--mount=type=secret", ".env", "credential"} {
			if strings.Contains(dockerfile, needle) {
				t.Errorf("%s: Dockerfile contains %q", language, needle)
			}
		}
		for _, line := range strings.Split(dockerfile, "\n") {
			instruction, _, _ := strings.Cut(line, " ")
			switch instruction {
			case "ARG", "ENV", "LABEL":
				upper := strings.ToUpper(line)
				for _, word := range []string{"KPV_", "PASSWORD", "SECRET", "TOKEN", "CREDENTIAL"} {
					if strings.Contains(upper, word) {
						t.Errorf("%s: %q names %s", language, line, word)
					}
				}
			}
		}
	}
}

// Installs come only from the declared manifests, in the build stage only.
func TestInstallsAreManifestDrivenOnlyInTheBuildStage(t *testing.T) {
	t.Parallel()
	wantInstall := map[string][]string{
		"python":     {"pip install --no-cache-dir -r generated/requirements.txt", "pip install --no-cache-dir -r requirements.txt"},
		"typescript": {"npm ci --prefix generated", "npm ci;"},
		"go":         {"GOFLAGS=-mod=readonly go build -C generated"},
	}
	forbidden := []string{"apt-get", "apk add", "npm install", "go get", "go mod tidy", ">>", "pip install --no-cache-dir -r http", "COPY .env"}
	for language := range languageDocuments {
		dockerfile := string(generateFor(t, language)["Dockerfile"])
		st := stages(t, dockerfile)
		if len(st) < 2 {
			t.Fatalf("%s: %d stages, want a build stage and a final stage", language, len(st))
		}
		buildBody, finalBody := st[0][1], st[len(st)-1][1]
		for _, install := range wantInstall[language] {
			if !strings.Contains(buildBody, install) {
				t.Errorf("%s: build stage lacks the manifest install %q", language, install)
			}
		}
		for _, needle := range forbidden {
			if strings.Contains(dockerfile, needle) {
				t.Errorf("%s: Dockerfile contains %q, which is not a manifest-driven install", language, needle)
			}
		}
		// Every pip/npm/go install sits in the build stage; the final stage
		// holds no package-manager or build cache work.
		for _, needle := range []string{"pip install", "npm ci", "go build", ".cache"} {
			if strings.Contains(finalBody, needle) {
				t.Errorf("%s: final stage contains %q", language, needle)
			}
		}
		// The user's manifest installs only when it exists (the shell test),
		// never by creating or editing a manifest.
		switch language {
		case "python":
			if !strings.Contains(buildBody, "if [ -f requirements.txt ]") {
				t.Errorf("python: the user requirements install is not conditional on the file existing in the context")
			}
		case "typescript":
			if !strings.Contains(buildBody, "if [ -f package-lock.json ]") {
				t.Errorf("typescript: the user install is not conditional on the lockfile existing in the context")
			}
		case "go":
			if strings.Contains(finalBody, "golang:") || strings.Contains(finalBody, "/usr/local/go") {
				t.Errorf("go: the final stage holds a Go toolchain")
			}
		}
		// The build stage carries the whole pipeline context, src/ included.
		if !strings.Contains(buildBody, "COPY . /work") {
			t.Errorf("%s: build stage does not copy the pipeline context (src/ included)", language)
		}
	}
}

func TestFinalStageUserIsTheFixedNumericUIDGID(t *testing.T) {
	t.Parallel()
	for language := range languageDocuments {
		dockerfile := string(generateFor(t, language)["Dockerfile"])
		st := stages(t, dockerfile)
		users := regexp.MustCompile(`(?m)^USER\s+(\d+):(\d+)\s*$`).FindAllStringSubmatch(st[len(st)-1][1], -1)
		if len(users) != 1 {
			t.Fatalf("%s: final stage USER lines %v, want one numeric UID:GID", language, users)
		}
		uid, _ := strconv.Atoi(users[0][1])
		gid, _ := strconv.Atoi(users[0][2])
		if uid == 0 || gid == 0 {
			t.Errorf("%s: USER %s:%s is root", language, users[0][1], users[0][2])
		}
		if got := users[0][1] + ":" + users[0][2]; got != userIDGID {
			t.Errorf("%s: USER %s, want the fixed %s CLAUDE.md records", language, got, userIDGID)
		}
	}
}

func TestDockerignoreExcludesTheRequiredPatterns(t *testing.T) {
	t.Parallel()
	required := []string{".env", ".env.*", ".git", "node_modules", ".venv", "__pycache__", "generated/kpv-manifest.json"}
	for language := range languageDocuments {
		ignore := string(generateFor(t, language)["Dockerfile.dockerignore"])
		lines := map[string]bool{}
		for _, line := range strings.Split(ignore, "\n") {
			lines[strings.TrimSpace(line)] = true
		}
		for _, pattern := range required {
			if !lines[pattern] {
				t.Errorf("%s: Dockerfile.dockerignore lacks %q", language, pattern)
			}
		}
	}
}
