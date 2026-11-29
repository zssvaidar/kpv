package manifests

import (
	"fmt"
	"strings"
	"testing"
)

func TestRequirementsTxtLinesAreReadAsPipReadsThem(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", strings.Join([]string{
		"# a whole-line comment",      // 1
		"",                            // 2
		"   # an indented comment \\", // 3: a comment never continues
		"Confluent_Kafka[avro]>=2 # after whitespace", // 4
		"requests==2.* \\",                           // 5
		"    --hash=sha256:abcd",                     // 6
		"-r other.txt",                               // 7
		"-c constraints.txt",                         // 8
		"-e git+https://host/x.git#egg=x",            // 9
		"--index-url https://host/simple",            // 10
		"https://host/pkg-1.0.tar.gz",                // 11
		"./local/path",                               // 12
		"/abs/path",                                  // 13
		"pkg-1.0-py3-none-any.whl",                   // 14
		"Zope.Interface ; python_version < \"3.11\"", // 15
		"name @ https://host/x.whl",                  // 16
		"my__weird...name (>=1)",                     // 17
		"url#not-a-comment",                          // 18: # without whitespace is not a comment
		"conf\\",                                     // 19
		"luent-kafka",                                // 20: one requirement, continued
		"REQUESTS",                                   // 21: once
		"\tpyyaml\r",                                 // 22
		"C:\\path\\x.whl",                            // 23
		"--extra-index-url=https://host/",            // 24
		"\\",                                         // 25: a lone continuation at the end
	}, "\n"))
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{{
		File: "requirements.txt", Kind: Requirements, Outcome: Parsed,
		Dependencies: names("confluent-kafka", "requests", "zope-interface", "name", "my-weird-name",
			"pyyaml"),
		Clients: []string{"confluent-kafka"},
		Findings: []Finding{
			{UnsupportedLine, 7}, {UnsupportedLine, 8}, {UnsupportedLine, 9}, {UnsupportedLine, 10},
			{UnsupportedLine, 11}, {UnsupportedLine, 12}, {UnsupportedLine, 13}, {UnsupportedLine, 14},
			{UnsupportedLine, 18}, {UnsupportedLine, 23}, {UnsupportedLine, 24},
		},
	}}})
}

// A continued option is one finding, at the line it starts on.
func TestAContinuedUnsupportedLineIsCountedAtItsFirstLine(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", "a\n--index-url \\\n  https://host/\nb\n")
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{{
		File: "requirements.txt", Kind: Requirements, Outcome: Parsed,
		Dependencies: names("a", "b"), Findings: []Finding{{UnsupportedLine, 2}},
	}}})
}

func TestPythonClientsMatchAfterNormalizing(t *testing.T) {
	t.Parallel()
	for _, spelling := range []string{"confluent_kafka", "Confluent.Kafka", "CONFLUENT--KAFKA==2.16.2", "confluent-kafka[avro,schemaregistry]"} {
		tr := newTree(t)
		tr.write("requirements.txt", spelling+"\n")
		same(t, tr.mustDetect("").Manifests[0].Clients, []string{"confluent-kafka"})
	}
	tr := newTree(t)
	tr.write("requirements.txt", "confluent-kafka-extra\nconfluent\n@confluentinc/kafka-javascript\ngithub.com/twmb/franz-go\n")
	if clients := tr.mustDetect("").Manifests[0].Clients; len(clients) != 0 {
		t.Errorf("clients %v, want none", clients)
	}
}

func TestPackageJSONReadsOnlyDependenciesAndDevDependenciesAsWritten(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("package.json", `{
  "name": "user",
  "devDependencies": {"Vitest": "^3", "@types/node": "^24"},
  "peerDependencies": {"@confluentinc/kafka-javascript": "1"},
  "optionalDependencies": {"kafkajs": "2"},
  "scripts": {"dependencies": "x"},
  "nested": {"dependencies": {"hidden": "1"}},
  "dependencies": {"@confluentinc/kafka-javascript": "1.11.0", "zod": "^3", "zod": "^4", "Vitest": "1"}
}`)
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{entry("package.json", PackageJSON, Parsed, []Dependency{
		{Name: "Vitest", Section: SectionDevDependencies},
		{Name: "@types/node", Section: SectionDevDependencies},
		{Name: "@confluentinc/kafka-javascript", Section: SectionDependencies},
		{Name: "zod", Section: SectionDependencies},
		{Name: "Vitest", Section: SectionDependencies},
	}, "@confluentinc/kafka-javascript")}})
}

func TestPackageJSONClientIsMatchedExactly(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"@ConfluentInc/kafka-javascript", "@confluentinc/kafka-javascript-extra", "confluent-kafka", "kafka-javascript"} {
		tr := newTree(t)
		tr.write("package.json", fmt.Sprintf(`{"dependencies": {%q: "1"}}`, name))
		if clients := tr.mustDetect("").Manifests[0].Clients; len(clients) != 0 {
			t.Errorf("%s: clients %v, want none", name, clients)
		}
	}
	tr := newTree(t)
	tr.write("package.json", `{"devDependencies": {"@confluentinc/kafka-javascript": "1"}}`)
	same(t, tr.mustDetect("").Manifests[0].Clients, []string{"@confluentinc/kafka-javascript"})
}

func TestPackageJSONWithNeitherSectionIsParsedEmpty(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("package.json", "\ufeff{\"name\": \"x\", \"dependencies\": {}}")
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{entry("package.json", PackageJSON, Parsed, nil)}})
}

func TestGoModReadsEveryRequireAndReadsPastTheRest(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("go.mod", "// a comment\n"+
		"module kpv.local/user // the user's module\n"+
		"\n"+
		"go 1.27.3\n"+
		"toolchain go1.27.3\n"+
		"godebug default=go1.21\n"+
		"godebug (\n\tpanicnil=1\n)\n"+
		"require github.com/twmb/franz-go v1.22.3\n"+
		"require (\n"+
		"\t// inside a block\n"+
		"\tgithub.com/twmb/franz-go/pkg/kadm v1.16.0\n"+
		"\t\"github.com/klauspost/compress\" v1.18.0 // indirect\n"+
		"\t`github.com/pierrec/lz4/v4` v4.1.22 // indirect; why\n"+
		"\tgolang.org/x/crypto v0.40.0 // indirectly not\n"+
		"\tgithub.com/twmb/franz-go v1.22.3\n"+
		")\n"+
		"require ()\n"+
		"replace github.com/twmb/franz-go => ../franz-go\n"+
		"replace (\n\tgolang.org/x/net => golang.org/x/net v0.1.0\n)\n"+
		"exclude golang.org/x/text v0.3.0\n"+
		"exclude (\n\tgolang.org/x/sys v0.1.0\n)\n"+
		"retract v1.0.0\n"+
		"retract [v1.1.0, v1.2.0]\n"+
		"retract (\n\tv0.9.0 // a reason\n)\n"+
		"tool golang.org/x/tools/cmd/stringer\n"+
		"tool (\n\tgolang.org/x/tools/cmd/goimports\n)\n")
	same(t, tr.mustDetect(""), Report{Manifests: []Manifest{entry("go.mod", GoMod, Parsed, []Dependency{
		{Name: "github.com/twmb/franz-go"},
		{Name: "github.com/twmb/franz-go/pkg/kadm"},
		{Name: "github.com/klauspost/compress", Indirect: true},
		{Name: "github.com/pierrec/lz4/v4", Indirect: true},
		{Name: "golang.org/x/crypto"},
	}, "github.com/twmb/franz-go")}})
}

func TestGoModClientIsTheExactModulePath(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("go.mod", "module x\nrequire (\n\tgithub.com/twmb/franz-go/pkg/kadm v1.16.0\n\tgithub.com/twmb/franz-go/pkg/kmsg v1.11.0\n\tgithub.com/TWMB/franz-go v1.0.0\n)\n")
	if clients := tr.mustDetect("").Manifests[0].Clients; len(clients) != 0 {
		t.Errorf("clients %v, want none", clients)
	}
}

func TestGoModLinesItCannotReadAreUnparseable(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"module x\nrequire github.com/a/b\n",
		"module x\nrequire github.com/a/b v1 extra\n",
		"module x\nrequire (\n\tgithub.com/a/b\n)\n",
		"module x\nrequire (\n\tgithub.com/a/b v1.0.0\n",
		"module x\nfrobnicate github.com/a/b v1\n",
		"module x\nrequire \"github.com/a/b v1\n",
		"module x\nrequire \"\\q\" v1\n",
		"module x\n)\n",
		"module x\n\"require\" a v1\n",
		"module x\nrequire ( a v1 )\n",
	} {
		tr := newTree(t)
		tr.write("go.mod", text)
		same(t, tr.mustDetect(""), Report{Manifests: []Manifest{{File: "go.mod", Kind: GoMod, Outcome: Unparseable}}})
	}
}

func TestTheTableStartsFromTheRuntimeClientsOf89(t *testing.T) {
	t.Parallel()
	same(t, Clients(), []Client{
		{Requirements, "confluent-kafka"},
		{PackageJSON, "@confluentinc/kafka-javascript"},
		{GoMod, "github.com/twmb/franz-go"},
	})
}

// A client is matched only in its own manifest kind.
func TestAClientIsMatchedOnlyInItsOwnEcosystem(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("package.json", `{"dependencies": {"confluent-kafka": "1", "github.com/twmb/franz-go": "1"}}`)
	tr.write("go.mod", "module x\nrequire confluent-kafka v1.0.0\n")
	for _, manifest := range tr.mustDetect("").Manifests {
		if len(manifest.Clients) != 0 {
			t.Errorf("%s: clients %v, want none", manifest.File, manifest.Clients)
		}
	}
}
