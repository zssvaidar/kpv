// The Go half of the shared source-path corpus (#130): schema/fixtures/
// source-paths.json, which packages/web/src/blocks/source-buffer.test.ts
// reads on the TypeScript side. Each case drives the real ReadSource and
// WriteSource against a fixture pipeline, so a path class the agent's rule
// grows without a corpus entry -- or a corpus verdict that stops matching
// the agent -- fails here. The schema verdict is checked on the TypeScript
// side against customCodeReferenceSchema; here it is held to the invariants
// the recorded cases must keep (a schema-refused path is invalid on read
// and write, a generated write is a readable path).

package catalog

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const sourcePathsFixture = "../../../schema/fixtures/source-paths.json"

type sourcePathCase struct {
	Name   string `json:"name"`
	Why    string `json:"why"`
	Path   string `json:"path"`
	Schema string `json:"schema"`
	Read   string `json:"read"`
	Write  string `json:"write"`
}

func loadSourcePathCases(t *testing.T) []sourcePathCase {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(sourcePathsFixture))
	if err != nil {
		t.Fatalf("read the shared source-path corpus: %v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var corpus struct {
		Comment string           `json:"$comment"`
		Cases   []sourcePathCase `json:"cases"`
	}
	if err := decoder.Decode(&corpus); err != nil {
		t.Fatalf("decode the shared source-path corpus: %v", err)
	}
	if _, err := decoder.Token(); err != io.EOF {
		t.Fatalf("the shared source-path corpus has trailing data: %v", err)
	}
	if len(corpus.Cases) == 0 {
		t.Fatal("the shared source-path corpus is empty")
	}
	return corpus.Cases
}

// refusalKind is the catalog kind a corpus verdict names, for a refused one.
func refusalKind(t *testing.T, verdict string) ErrorKind {
	t.Helper()
	switch verdict {
	case "invalid":
		return KindInvalid
	case "reserved":
		return KindReserved
	case "generated":
		return KindGenerated
	}
	t.Fatalf("verdict %q is not a refusal kind", verdict)
	return ""
}

func TestSourcePathCorpusVerdictsMatchReadSourceAndWriteSource(t *testing.T) {
	t.Parallel()
	cases := loadSourcePathCases(t)

	// Coverage is held, not assumed: dropping every case of a class (all
	// reserved, all generated writes, every schema-refused path, every
	// path the schema lets through but the agent refuses) fails here even
	// though the remaining cases still pass.
	var covers struct {
		readAllowed, readInvalid, readReserved     bool
		writeGenerated, schemaRefused, schemaLeaks bool
	}
	names := map[string]bool{}
	paths := map[string]bool{}
	for _, tc := range cases {
		if names[tc.Name] {
			t.Errorf("corpus case %q is named twice", tc.Name)
		}
		names[tc.Name] = true
		if paths[tc.Path] {
			t.Errorf("corpus path %q appears twice (%s)", tc.Path, tc.Name)
		}
		paths[tc.Path] = true
		switch tc.Read {
		case "allowed":
			covers.readAllowed = true
		case "invalid":
			covers.readInvalid = true
			if tc.Write != "invalid" {
				t.Errorf("%s: an invalid read path must be invalid on write, corpus says %q", tc.Name, tc.Write)
			}
		case "reserved":
			covers.readReserved = true
			if tc.Write != "reserved" {
				t.Errorf("%s: a reserved read path must be reserved on write, corpus says %q", tc.Name, tc.Write)
			}
		}
		if tc.Write == "generated" {
			covers.writeGenerated = true
			if tc.Read != "allowed" {
				t.Errorf("%s: a generated write path must be readable, corpus read says %q", tc.Name, tc.Read)
			}
		}
		if tc.Write == "allowed" && tc.Read != "allowed" {
			t.Errorf("%s: a writable path must be readable, corpus read says %q", tc.Name, tc.Read)
		}
		switch tc.Schema {
		case "accepted":
			if tc.Read == "invalid" {
				covers.schemaLeaks = true
			}
		case "refused":
			covers.schemaRefused = true
			if tc.Read != "invalid" || tc.Write != "invalid" {
				t.Errorf("%s: a schema-refused path must be invalid on read and write, corpus says read %q write %q", tc.Name, tc.Read, tc.Write)
			}
		default:
			t.Errorf("%s: schema verdict %q, want accepted or refused", tc.Name, tc.Schema)
		}
	}
	if !covers.readAllowed || !covers.readInvalid || !covers.readReserved || !covers.writeGenerated || !covers.schemaRefused || !covers.schemaLeaks {
		t.Errorf("the corpus no longer covers every path class: %+v", covers)
	}

	w, root, orders := sourceWorld(t)
	dir := filepath.Join(root, "orders")
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var readHash string
			if tc.Read == "allowed" {
				// Put the file there first: allowed must mean the path rule
				// allows it, not that a missing file answers something else.
				write(t, filepath.Join(dir, filepath.FromSlash(tc.Path)), "corpus\n")
				got, err := w.catalog.ReadSource(orders, tc.Path)
				if err != nil {
					t.Fatalf("read %q (%s): %v", tc.Path, tc.Why, err)
				}
				readHash = got.SHA256
				if wantGenerated := tc.Write == "generated"; got.Generated != wantGenerated {
					t.Errorf("read %q: Generated is %v, want %v", tc.Path, got.Generated, wantGenerated)
				}
			} else {
				if _, err := w.catalog.ReadSource(orders, tc.Path); sourceKind(t, err) != refusalKind(t, tc.Read) {
					t.Errorf("read %q (%s): %v, want %s", tc.Path, tc.Why, err, tc.Read)
				}
			}

			switch tc.Write {
			case "allowed":
				if readHash == "" {
					t.Fatalf("%s: writable case %q was not read first", tc.Name, tc.Path)
				}
				sum, err := w.catalog.WriteSource(SourceWrite{
					Location: orders, Path: tc.Path, Text: "written\n", ExpectedSHA256: readHash,
				})
				if err != nil {
					t.Errorf("write %q (%s): %v", tc.Path, tc.Why, err)
				} else if sum != hashOf("written\n") {
					t.Errorf("write %q answered hash %q", tc.Path, sum)
				}
			case "generated":
				if readHash == "" {
					t.Fatalf("%s: generated case %q was not read first", tc.Name, tc.Path)
				}
				_, err := w.catalog.WriteSource(SourceWrite{
					Location: orders, Path: tc.Path, Text: "written\n", ExpectedSHA256: readHash,
				})
				if sourceKind(t, err) != KindGenerated {
					t.Errorf("write %q (%s): %v, want generated", tc.Path, tc.Why, err)
				}
			default:
				_, err := w.catalog.WriteSource(SourceWrite{
					Location: orders, Path: tc.Path, Text: "written\n", ExpectedAbsent: true,
				})
				if sourceKind(t, err) != refusalKind(t, tc.Write) {
					t.Errorf("write %q (%s): %v, want %s", tc.Path, tc.Why, err, tc.Write)
				}
			}
		})
	}
}
