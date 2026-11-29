package detect

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/manifests"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

const (
	pyImport = "from confluent_kafka import Consumer\n"
	tsImport = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\n"
	goImport = "package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n"

	pyReason = "it imports confluent_kafka"
	tsReason = "it imports @confluentinc/kafka-javascript"
	goReason = "it imports github.com/twmb/franz-go"

	requirements = "confluent-kafka==2.16.2\nrequests\n"
	packageJSON  = `{"dependencies": {"@confluentinc/kafka-javascript": "1.11.0"}}`
	goMod        = "module kpv.local/user\n\ngo 1.27\n\nrequire github.com/twmb/franz-go v1.22.3\n"
)

func TestASingleLanguageTreeReportsItsLanguageAndEveryCandidateRanked(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", requirements)
	tr.write("consumer.py", pyImport)
	tr.write("main.py", "import os\nimport confluent_kafka\n")
	tr.write("util.py", "import os\n")
	tr.write("jobs/__main__.py", pyImport)
	report := tr.mustDetect()
	declares := "requirements.txt declares confluent-kafka"
	same(t, report.Languages, []LanguageFound{{Language: Python, Manifests: []string{"requirements.txt"}, SourceFiles: 4}})
	same(t, report.Candidates, []Candidate{
		{Path: "main.py", Language: Python, Reasons: []string{ReasonEntryPointName, ReasonTopLevel, pyReason, declares}},
		{Path: "jobs/__main__.py", Language: Python, Reasons: []string{ReasonEntryPointName, pyReason, declares}},
		{Path: "consumer.py", Language: Python, Reasons: []string{ReasonTopLevel, pyReason, declares}},
	})
	same(t, report.Outcome, Found)
	if report.Stopped || len(report.Warnings) != 0 {
		t.Errorf("stopped %v, warnings %v", report.Stopped, report.Warnings)
	}
	if len(report.Manifests.Manifests) != 1 || report.Manifests.Manifests[0].Kind != manifests.Requirements {
		t.Errorf("the manifests report is not carried: %+v", report.Manifests)
	}
}

func TestTwoCandidatesAreBothReturnedAndNoneIsChosen(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("a/producer.ts", tsImport)
	tr.write("b/consumer.js", "const { KafkaJS } = require('@confluentinc/kafka-javascript');\n")
	report := tr.mustDetect()
	same(t, paths(report), []string{"a/producer.ts", "b/consumer.js"})
	same(t, report.Candidates[0].Reasons, []string{tsReason})
	same(t, report.Languages, []LanguageFound{{Language: TypeScript, SourceFiles: 2}})
}

func TestAPolyglotTreeReportsEveryLanguageAndCandidatesInEachWithNoWinner(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", requirements)
	tr.write("package.json", packageJSON)
	tr.write("go.mod", goMod)
	tr.write("py/app.py", pyImport)
	tr.write("web/index.ts", tsImport)
	tr.write("web/helper.mts", "export const x = 1;\n")
	report := tr.mustDetect()
	same(t, report.Languages, []LanguageFound{
		{Language: Python, Manifests: []string{"requirements.txt"}, SourceFiles: 1},
		{Language: TypeScript, Manifests: []string{"package.json"}, SourceFiles: 2},
		{Language: Go, Manifests: []string{"go.mod"}},
	})
	same(t, report.Candidates, []Candidate{
		{Path: "py/app.py", Language: Python, Reasons: []string{ReasonEntryPointName, pyReason, "requirements.txt declares confluent-kafka"}},
		{Path: "web/index.ts", Language: TypeScript, Reasons: []string{ReasonEntryPointName, tsReason, "package.json declares @confluentinc/kafka-javascript"}},
	})
	same(t, report.Outcome, Found)
	same(t, len(report.Manifests.Manifests), 3)
}

func TestAGoCandidate(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("go.mod", goMod)
	tr.write("cmd/worker/main.go", goImport)
	tr.write("main.go", "package main\n\nimport \"fmt\"\n")
	report := tr.mustDetect()
	same(t, report.Candidates, []Candidate{{Path: "cmd/worker/main.go", Language: Go,
		Reasons: []string{ReasonEntryPointName, goReason, "go.mod declares github.com/twmb/franz-go"}}})
}

// A manifest with no recognized client, or one that is not parsed, gives no
// reason but still counts as its language.
func TestAManifestWithoutAClientGivesNoReason(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("pyproject.toml", "[project]\ndependencies = [\"confluent-kafka\"]\n")
	tr.write("requirements.txt", "requests\n")
	tr.write("main.py", pyImport)
	report := tr.mustDetect()
	same(t, report.Languages, []LanguageFound{{Language: Python, Manifests: []string{"requirements.txt", "pyproject.toml"}, SourceFiles: 1}})
	same(t, report.Candidates, []Candidate{{Path: "main.py", Language: Python, Reasons: []string{ReasonEntryPointName, ReasonTopLevel, pyReason}}})
}

func TestTheRankingIsNameThenDepthThenPathAndTheSameEveryTime(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	for _, name := range []string{
		"z.py", "a.py", "b/a.py", "a/z.py", "a/b/c/main.py", "b/index.js", "main.go", "x/y/app.py", "index.ts", "c/main.ts",
	} {
		switch {
		case strings.HasSuffix(name, ".py"):
			tr.write(name, pyImport)
		case strings.HasSuffix(name, ".go"):
			tr.write(name, goImport)
		default:
			tr.write(name, tsImport)
		}
	}
	want := []string{
		"index.ts", "main.go", "b/index.js", "c/main.ts", "x/y/app.py", "a/b/c/main.py",
		"a.py", "z.py", "a/z.py", "b/a.py",
	}
	for range 3 {
		same(t, paths(tr.mustDetect()), want)
	}
}

func TestNoFileInAnExcludedDirectoryIsEverACandidate(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	excludedNames := []string{".git", "node_modules", ".venv", "venv", "__pycache__", "vendor", "dist", "build", ".hidden", ".cache"}
	for name := range excludedDirectories {
		found := false
		for _, listed := range excludedNames {
			found = found || listed == name
		}
		if !found {
			t.Fatalf("excluded directory %s is not in this test", name)
		}
	}
	for _, name := range excludedNames {
		tr.write(name+"/main.py", pyImport)
		tr.write(name+"/index.ts", tsImport)
		tr.write("src/"+name+"/main.go", goImport)
	}
	tr.write("src/consumer.py", pyImport)
	report := tr.mustDetect()
	same(t, paths(report), []string{"src/consumer.py"})
	same(t, report.Languages, []LanguageFound{{Language: Python, SourceFiles: 1}})
	// The directory detected in is walked whatever its name.
	report, err := tr.detect("node_modules", MaxEntries)
	if err != nil {
		t.Fatal(err)
	}
	same(t, paths(report), []string{"index.ts", "main.py"})
}

func TestSupportedSourceWithNoCandidateIsNoCandidate(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", requirements)
	tr.write("main.py", "from kafka import KafkaConsumer\n")
	tr.write("lib/index.js", "console.log('hello');\n")
	report := tr.mustDetect()
	same(t, report.Outcome, NoCandidate)
	same(t, report.Candidates, []Candidate(nil))
	same(t, report.Languages, []LanguageFound{
		{Language: Python, Manifests: []string{"requirements.txt"}, SourceFiles: 1},
		{Language: TypeScript, SourceFiles: 1},
	})
}

func TestAJavaProjectIsNoSupportedLanguage(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("pom.xml", "<project/>\n")
	tr.write("src/main/java/Main.java", "import org.apache.kafka.clients.consumer.KafkaConsumer;\n")
	tr.write("README.md", "import confluent_kafka\n")
	report := tr.mustDetect()
	same(t, report.Outcome, NoSupportedLanguage)
	same(t, report.Languages, []LanguageFound(nil))
	same(t, report.Candidates, []Candidate(nil))

	// A manifest of a supported language is still reported as found, but
	// with no source file of one the outcome is the same, never mapped to it.
	tr.write("package.json", packageJSON)
	report = tr.mustDetect()
	same(t, report.Outcome, NoSupportedLanguage)
	same(t, report.Languages, []LanguageFound{{Language: TypeScript, Manifests: []string{"package.json"}}})
}

func TestAnEmptyDirectoryIsNoSupportedLanguage(t *testing.T) {
	t.Parallel()
	report := newTree(t).mustDetect()
	same(t, report.Outcome, NoSupportedLanguage)
	same(t, report.Manifests.Findings, []manifests.Finding{{Kind: manifests.NoManifest}})
}

func TestEverySourceExtensionIsItsLanguage(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("a.py", pyImport)
	tr.write("b.ts", tsImport)
	tr.write("c.mts", tsImport)
	tr.write("d.js", tsImport)
	tr.write("e.mjs", tsImport)
	tr.write("f.go", goImport)
	for _, other := range []string{"g.cjs", "h.tsx", "i.jsx", "j.pyc", "k.txt", "py", "l.PY"} {
		tr.write(other, pyImport+tsImport+goImport)
	}
	// A file's import is matched for its own language only.
	tr.write("m.py", tsImport+goImport)
	report := tr.mustDetect()
	got := []string{}
	for _, candidate := range report.Candidates {
		got = append(got, candidate.Path+" "+string(candidate.Language))
	}
	same(t, got, []string{"a.py python", "b.ts typescript", "c.mts typescript", "d.js typescript", "e.mjs typescript", "f.go go"})
}

func TestALargeOrNonTextSourceFileIsNotReadOrACandidate(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("at-limit.py", pyImport+strings.Repeat("#", MaxSourceSize-len(pyImport)))
	tr.write("big.py", pyImport+strings.Repeat("#", MaxSourceSize+1-len(pyImport)))
	tr.write("latin1.py", pyImport+"# caf\xe9\n")
	tr.write("nul.ts", tsImport+"\x00")
	report := tr.mustDetect()
	same(t, paths(report), []string{"at-limit.py"})
	same(t, report.Warnings, []Warning{{Path: "big.py", Kind: TooLarge}, {Path: "latin1.py", Kind: NotText}, {Path: "nul.ts", Kind: NotText}})
	same(t, report.Languages, []LanguageFound{{Language: Python, SourceFiles: 3}, {Language: TypeScript, SourceFiles: 1}})
}

func TestLinksAreNotFollowedAndAFIFOIsNotOpened(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("real/consumer.py", pyImport)
	if err := os.Symlink("real/consumer.py", tr.path("main.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", tr.path("linked")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/app.py", tr.path("app.py")); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, tr.path("index.ts"))
	report := tr.mustDetect()
	same(t, paths(report), []string{"real/consumer.py"})
	same(t, report.Warnings, []Warning(nil))
	same(t, report.Languages, []LanguageFound{{Language: Python, SourceFiles: 1}})
}

func TestAnUnreadableEntryIsOneWarningAndTheRestIsStillWalked(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	tr := newTree(t)
	tr.write("a/secret.py", pyImport)
	tr.write("b/locked/main.py", pyImport)
	tr.write("c/unsearchable/main.py", pyImport)
	tr.write("d/consumer.py", pyImport)
	for path, mode := range map[string]os.FileMode{"a/secret.py": 0o000, "b/locked": 0o000, "c/unsearchable": 0o444} {
		if err := os.Chmod(tr.path(path), mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(tr.path(path), 0o755) })
	}
	report := tr.mustDetect()
	same(t, paths(report), []string{"d/consumer.py"})
	same(t, report.Warnings, []Warning{
		{Path: "a/secret.py", Kind: Unreadable},
		{Path: "b/locked", Kind: Unreadable},
		{Path: "c/unsearchable", Kind: Unreadable},
	})
}

func TestTheWalkStopsAtTheEntryLimitAndSaysSo(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	// Name order, files of a directory before its subdirectories: a, b/,
	// c.py, then b/'s main.py.
	tr.write("a.py", pyImport)
	tr.write("b/main.py", pyImport)
	tr.write("c.py", pyImport)
	cases := []struct {
		limit   int
		stopped bool
		want    []string
	}{
		{1, true, []string{"a.py"}},
		{3, true, []string{"a.py", "c.py"}},
		{4, false, []string{"b/main.py", "a.py", "c.py"}},
		{5, false, []string{"b/main.py", "a.py", "c.py"}},
	}
	for _, c := range cases {
		report, err := tr.detect("", c.limit)
		if err != nil {
			t.Fatal(err)
		}
		if report.Stopped != c.stopped {
			t.Errorf("limit %d: stopped %v, want %v", c.limit, report.Stopped, c.stopped)
		}
		same(t, paths(report), c.want)
	}
}

func TestTheDocumentedEntryLimitIsTheOneDetectUses(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	for i := range MaxEntries {
		tr.write(fmt.Sprintf("f%05d.txt", i), "")
	}
	report := tr.mustDetect()
	if report.Stopped {
		t.Error("MaxEntries entries stopped the walk")
	}
	tr.write("z.py", pyImport)
	report = tr.mustDetect()
	if !report.Stopped || len(report.Candidates) != 0 {
		t.Errorf("entry %d: stopped %v, candidates %v", MaxEntries+1, report.Stopped, report.Candidates)
	}
}

func TestASubdirectoryGivesPathsRelativeToIt(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("main.py", pyImport)
	tr.write("pipelines/orders/requirements.txt", requirements)
	tr.write("pipelines/orders/src/main.py", pyImport)
	report, err := tr.detect("pipelines/orders", MaxEntries)
	if err != nil {
		t.Fatal(err)
	}
	same(t, report.Candidates, []Candidate{{Path: "src/main.py", Language: Python,
		Reasons: []string{ReasonEntryPointName, pyReason, "requirements.txt declares confluent-kafka"}}})
}

// The error is the directory's own: a pin closed before (or while) detecting
// ends the detection with forbidden, rather than a report of warnings.
func TestADirectoryNoLongerAuthorizedIsAnError(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("main.py", pyImport)
	guard, err := projectfs.New(tr.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	resolved, err := guard.Resolve(tr.root)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := resolved.Pin()
	if err != nil {
		t.Fatal(err)
	}
	_ = pin.Close()
	if _, err := Detect(pin.Path()); !projectfs.IsForbidden(err) {
		t.Errorf("got %v, want forbidden", err)
	}
}
