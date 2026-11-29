package manifests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

const (
	pythonWithClient = "confluent-kafka==2.16.2\nrequests>=2\n"
	pythonNoClient   = "requests>=2\nkafka-python==2.0.2\n"
	nodeWithClient   = `{"type": "module", "dependencies": {"@confluentinc/kafka-javascript": "1.11.0", "zod": "^3"}}`
	nodeNoClient     = `{"dependencies": {"kafkajs": "^2"}, "devDependencies": {"vitest": "^3"}}`
	goWithClient     = "module kpv.local/user\n\ngo 1.27\n\nrequire github.com/twmb/franz-go v1.22.3\n"
	goNoClient       = "module kpv.local/user\n\ngo 1.27\n\nrequire github.com/IBM/sarama v1.45.0\n"
)

func TestEachManifestKindWithAndWithoutARecognizedClient(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, file, text string
		want             Manifest
	}{
		{"python client", "requirements.txt", pythonWithClient,
			entry("requirements.txt", Requirements, Parsed, names("confluent-kafka", "requests"), "confluent-kafka")},
		{"python none", "requirements.txt", pythonNoClient,
			entry("requirements.txt", Requirements, Parsed, names("requests", "kafka-python"))},
		{"node client", "package.json", nodeWithClient,
			entry("package.json", PackageJSON, Parsed, []Dependency{
				{Name: "@confluentinc/kafka-javascript", Section: SectionDependencies},
				{Name: "zod", Section: SectionDependencies},
			}, "@confluentinc/kafka-javascript")},
		{"node none", "package.json", nodeNoClient,
			entry("package.json", PackageJSON, Parsed, []Dependency{
				{Name: "kafkajs", Section: SectionDependencies},
				{Name: "vitest", Section: SectionDevDependencies},
			})},
		{"go client", "go.mod", goWithClient,
			entry("go.mod", GoMod, Parsed, names("github.com/twmb/franz-go"), "github.com/twmb/franz-go")},
		{"go none", "go.mod", goNoClient,
			entry("go.mod", GoMod, Parsed, names("github.com/IBM/sarama"))},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr := newTree(t)
			tr.write(c.file, c.text)
			same(t, tr.mustDetect(""), Report{Manifests: []Manifest{c.want}})
		})
	}
}

func TestAllFourInOneDirectoryAreReportedInOrderWithNoPrimary(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("go.mod", goWithClient)
	tr.write("package.json", nodeWithClient)
	tr.write("pyproject.toml", "[project]\nname = \"x\"\ndependencies = [\"confluent-kafka\"]\n")
	tr.write("requirements.txt", pythonWithClient)
	report := tr.mustDetect("")
	same(t, report, Report{Manifests: []Manifest{
		entry("requirements.txt", Requirements, Parsed, names("confluent-kafka", "requests"), "confluent-kafka"),
		entry("pyproject.toml", Pyproject, NotParsed, nil),
		entry("package.json", PackageJSON, Parsed, []Dependency{
			{Name: "@confluentinc/kafka-javascript", Section: SectionDependencies},
			{Name: "zod", Section: SectionDependencies},
		}, "@confluentinc/kafka-javascript"),
		entry("go.mod", GoMod, Parsed, names("github.com/twmb/franz-go"), "github.com/twmb/franz-go"),
	}})
}

func TestPyprojectAloneIsDetectedNotParsed(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("pyproject.toml", "[project]\ndependencies = [\"confluent-kafka>=2\"]\n")
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{entry("pyproject.toml", Pyproject, NotParsed, nil)}})
}

func TestRequirementsAndPyprojectTogetherAreBothReported(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", "requests\n")
	tr.write("pyproject.toml", "[project]\n")
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{
		entry("requirements.txt", Requirements, Parsed, names("requests")),
		entry("pyproject.toml", Pyproject, NotParsed, nil),
	}})
}

// Only that directory, only the exact names: a manifest below it, beside it
// in another case, or under another name is not one.
func TestNoManifestIsOneFindingNotAnError(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("pipeline.yaml", "x\n")
	tr.write("Requirements.txt", "confluent-kafka\n")
	tr.write("requirements-dev.txt", "confluent-kafka\n")
	tr.write("PACKAGE.JSON", "{}")
	tr.write("generated/requirements.txt", "confluent-kafka\n")
	tr.write("generated/package.json", "{}")
	tr.write("sub/go.mod", "module x\n")
	same(t, tr.mustDetect(""), Report{Findings: []Finding{{Kind: NoManifest}}})

	empty := newTree(t)
	same(t, empty.mustDetect(""), Report{Findings: []Finding{{Kind: NoManifest}}})
}

// A pipeline directory inside the root is looked in, not the root above it.
func TestADirectoryInsideTheRootIsLookedInAlone(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", "requests\n")
	tr.write("billing/go.mod", goNoClient)
	same(t, tr.mustDetect("billing"), Report{Manifests: []Manifest{
		entry("go.mod", GoMod, Parsed, names("github.com/IBM/sarama")),
	}})
}

// Each warning kind is one entry with the file name and its kind, and the
// other manifests in the directory are still read.
func TestEachWarningKindIsOneEntryAndTheOthersAreStillRead(t *testing.T) {
	t.Parallel()
	good := entry("go.mod", GoMod, Parsed, names("github.com/twmb/franz-go"), "github.com/twmb/franz-go")
	cases := []struct {
		name    string
		file    string
		plant   func(t *testing.T, tr *tree, path string)
		outcome Outcome
	}{
		{"invalid json", "package.json", text("{\"dependencies\": {"), Unparseable},
		{"json top level array", "package.json", text(`["dependencies"]`), Unparseable},
		{"json top level string", "package.json", text(`"x"`), Unparseable},
		{"dependencies not an object", "package.json", text(`{"dependencies": ["a"]}`), Unparseable},
		{"dependency not a string", "package.json", text(`{"devDependencies": {"a": 1}}`), Unparseable},
		{"dependency an object", "package.json", text(`{"dependencies": {"a": {"version": "1"}}}`), Unparseable},
		{"not utf-8 requirements", "requirements.txt", text("requests\n\xff\xfe\n"), Unparseable},
		{"not utf-8 json", "package.json", text("{\"dependencies\": {\"\xff\": \"1\"}}"), Unparseable},
		{"not utf-8 pyproject", "pyproject.toml", text("name = \"\xff\"\n"), Unparseable},
		{"too large", "requirements.txt", text(strings.Repeat("a\n", MaxManifestSize/2+1)), TooLarge},
		{"too large pyproject", "pyproject.toml", text(strings.Repeat("#", MaxManifestSize+1)), TooLarge},
		{"a directory", "requirements.txt", func(t *testing.T, _ *tree, path string) { mkdir(t, path) }, NotRegularFile},
		{"a directory pyproject", "pyproject.toml", func(t *testing.T, _ *tree, path string) { mkdir(t, path) }, NotRegularFile},
		{"a fifo", "package.json", func(t *testing.T, _ *tree, path string) { mkfifo(t, path) }, NotRegularFile},
		{"a link to a manifest", "requirements.txt", func(t *testing.T, tr *tree, path string) {
			tr.write("real.txt", "confluent-kafka\n")
			symlink(t, "real.txt", path)
		}, NotRegularFile},
		{"a link outside", "package.json", func(t *testing.T, _ *tree, path string) { symlink(t, "/etc/passwd", path) }, NotRegularFile},
		{"a dangling link", "pyproject.toml", func(t *testing.T, _ *tree, path string) { symlink(t, "nowhere", path) }, NotRegularFile},
		{"unreadable", "requirements.txt", func(t *testing.T, _ *tree, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a file of mode 000")
			}
			if err := os.WriteFile(path, []byte("confluent-kafka\n"), 0o000); err != nil {
				t.Fatal(err)
			}
		}, Unreadable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := newTree(t)
			tr.write("go.mod", goWithClient)
			c.plant(t, tr, filepath.Join(tr.root, c.file))
			want := []Manifest{{File: c.file, Kind: kindOf(c.file), Outcome: c.outcome}, good}
			same(t, tr.mustDetect(""), Report{Manifests: want})
		})
	}
	t.Run("unparseable go.mod beside a manifest", func(t *testing.T) {
		tr := newTree(t)
		tr.write("requirements.txt", "confluent_kafka\n")
		tr.write("go.mod", "module x\nrequire github.com/twmb/franz-go\n")
		same(t, tr.mustDetect(""), Report{Manifests: []Manifest{
			entry("requirements.txt", Requirements, Parsed, names("confluent-kafka"), "confluent-kafka"),
			{File: "go.mod", Kind: GoMod, Outcome: Unparseable},
		}})
	})
	t.Run("exactly the limit is read", func(t *testing.T) {
		tr := newTree(t)
		tr.write("requirements.txt", "a\n"+strings.Repeat("#", MaxManifestSize-2))
		same(t, tr.mustDetect(""), Report{Manifests: []Manifest{entry("requirements.txt", Requirements, Parsed, names("a"))}})
	})
}

// The directory's own problems are Detect's error, not a manifest's.
func TestADirectoryThatCannotBeLookedInIsAnError(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("billing/requirements.txt", "requests\n")
	guard, err := projectfs.New(tr.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	resolved, err := guard.Resolve(filepath.Join(tr.root, "billing", "requirements.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Detect(resolved); projectfs.KindOf(err) != projectfs.KindNotDirectory {
		t.Errorf("a file: %v, want notDirectory", err)
	}
	if os.Geteuid() == 0 {
		return
	}
	billing := filepath.Join(tr.root, "billing")
	resolved, err = guard.Resolve(billing)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(billing, 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(billing, 0o755) }()
	if report, err := Detect(resolved); err == nil {
		t.Errorf("a directory that cannot be searched: %+v, want an error", report)
	}
}

func kindOf(file string) Kind {
	for _, f := range files {
		if f.name == file {
			return f.kind
		}
	}
	return ""
}

func text(content string) func(*testing.T, *tree, string) {
	return func(t *testing.T, _ *tree, path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
