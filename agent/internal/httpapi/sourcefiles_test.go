// The pipeline files endpoint (#91), against a real server, a real catalog
// and a real tree in a scratch home: the rejection matrix beside
// sources_test.go's, and the listing the page's tree will be built from.

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

const filesSecret = "files-secret-canary"

func filesPath(query url.Values) string {
	return "/api/pipelines/files?" + query.Encode()
}

// newFilesTree extends the source tree with what a listing has to sort,
// mark and leave out.
func newFilesTree(t *testing.T) *pipelinesTree {
	t.Helper()
	tree := newSourceTree(t)
	dir := filepath.Join(tree.root, "orders")
	for path, text := range map[string]string{
		".env":                  filesSecret + "\n",
		".gitignore":            ".env\n",
		"generated/main.py":     "# generated\n",
		"src/generated/mine.py": "mine\n",
		"src/pipeline.yaml":     "x: 1\n",
		"src/sub/nested.py":     "nested\n",
	} {
		full := filepath.Join(dir, path)
		mustMkdir(t, filepath.Dir(full))
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "src", "main.py"), filepath.Join(dir, "link.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	return tree
}

// listFiles lists path in orders, "" for the pipeline directory itself.
func (tree *pipelinesTree) listFiles(t *testing.T, path string) response {
	t.Helper()
	query := url.Values{"root": {tree.root}, "directory": {"orders"}}
	if path != "" {
		query.Set("path", path)
	}
	return tree.server.do(t, tree.server.allowed(filesPath(query)))
}

func filesOf(t *testing.T, answer response) SourceFiles {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 listing, got %s", answer)
	}
	if err := sourceSchemas(t).listings.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the listing is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var listing SourceFiles
	if err := json.Unmarshal([]byte(answer.Body), &listing); err != nil {
		t.Fatal(err)
	}
	if !sourcePairingsHold(&listing) {
		t.Fatalf("the listing breaks a pairing the schema states: %+v", listing)
	}
	return listing
}

func filesFailureOf(t *testing.T, answer response, kind SourceFilesErrorKind) SourceFilesError {
	t.Helper()
	want := sourceFilesFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	if err := sourceSchemas(t).listingFailure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure SourceFilesError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message || !sourcePairingsHold(&failure) {
		t.Fatalf("want a %s error with its fixed message, got %+v", kind, failure)
	}
	return failure
}

func TestTheFilesEndpointIsBehindTheChecks(t *testing.T) {
	t.Parallel()
	tree := newFilesTree(t)
	server := tree.server
	path := filesPath(url.Values{"root": {tree.root}, "directory": {"orders"}, "path": {"src"}})
	method, bare := methodAndPathOf(t, sourceFilesPattern)
	if bare != "/api/pipelines/files" {
		t.Fatalf("the files pattern is %q", sourceFilesPattern)
	}
	for name, want := range map[string]request{
		"no token":       {method: method, path: path, origins: []string{server.URL()}},
		"a wrong token":  {method: method, path: path, token: "wrong", origins: []string{server.URL()}},
		"a bad origin":   {method: method, path: path, token: server.Token().Secret(), origins: []string{"https://evil.example"}},
		"no origin":      {method: method, path: path, token: server.Token().Secret()},
		"nothing at all": {method: method, path: path},
	} {
		answer := server.do(t, want)
		if answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("%s with %s was not rejected: %s", sourceFilesPattern, name, answer)
		}
	}
	recorded := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(recorded, httptest.NewRequest(method, "http://"+server.Addr()+path, nil))
	if recorded.Code != rejectionStatus || recorded.Body.String() != rejectionBody {
		t.Errorf("the served handler answered an unauthorized %s with %d %q", sourceFilesPattern, recorded.Code, recorded.Body.String())
	}
	// The page's own GET is served, as #58 has it.
	if answer := server.do(t, server.pageFetch(path)); answer.Status != http.StatusOK {
		t.Errorf("the page's own listing was answered %s", answer)
	}
	// A server with no catalog rejects it uniformly too.
	bare1 := startServer(t, Options{})
	if answer := bare1.do(t, bare1.allowed(path)); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a server with no catalog answered %s with %s", sourceFilesPattern, answer)
	}
}

func TestTheFilesEndpointListsAPipelineDirectory(t *testing.T) {
	t.Parallel()
	tree := newFilesTree(t)

	top := filesOf(t, tree.listFiles(t, ""))
	if top.Root != tree.root || top.Directory == nil || *top.Directory != "orders" || top.Path != nil ||
		top.Truncated || top.HiddenCount != 2 {
		t.Fatalf("the pipeline directory listed as %+v", top)
	}
	size := func(entry SourceFileEntry) int {
		t.Helper()
		if entry.Size == nil {
			t.Fatalf("entry %+v has no size", entry)
		}
		return *entry.Size
	}
	wantTop := []struct {
		name                string
		kind                SourceFileEntryKind
		generated, reserved bool
	}{
		{"dir-link", SourceFileEntryKindLink, false, false},
		{"generated", SourceFileEntryKindDirectory, true, false},
		{"link.py", SourceFileEntryKindLink, false, false},
		{"pipeline.yaml", SourceFileEntryKindFile, false, true},
		{"src", SourceFileEntryKindDirectory, false, false},
	}
	if len(top.Entries) != len(wantTop) {
		t.Fatalf("the top listing is %+v, want %d entries", top.Entries, len(wantTop))
	}
	for i, want := range wantTop {
		entry := top.Entries[i]
		if entry.Name != want.name || entry.Kind != want.kind || entry.Generated != want.generated || entry.Reserved != want.reserved {
			t.Errorf("entry %d is %+v, want %+v", i, entry, want)
		}
		if (entry.Size != nil) != (want.kind == SourceFileEntryKindFile) {
			t.Errorf("entry %+v size pairing", entry)
		}
	}
	if got := size(top.Entries[3]); got != len(minimalPipeline) {
		t.Errorf("pipeline.yaml's size is %d, want %d", got, len(minimalPipeline))
	}
	// No answer and no log line carries .env, its text, or a real path.
	if strings.Contains(tree.server.logs.String(), filesSecret) || strings.Contains(tree.server.logs.String(), tree.home) {
		t.Errorf("a log line carries the secret or a path: %s", tree.server.logs.String())
	}

	src := filesOf(t, tree.listFiles(t, "src"))
	if src.Path == nil || *src.Path != "src" || src.HiddenCount != 0 || src.Truncated {
		t.Fatalf("listing src is %+v", src)
	}
	wantSrc := []SourceFileEntry{
		{Name: "generated", Kind: SourceFileEntryKindDirectory, Generated: false, Reserved: false},
		{Name: "main.py", Kind: SourceFileEntryKindFile, Generated: false, Reserved: false},
		{Name: "pipeline.yaml", Kind: SourceFileEntryKindFile, Generated: false, Reserved: false},
		{Name: "sub", Kind: SourceFileEntryKindDirectory, Generated: false, Reserved: false},
	}
	if len(src.Entries) != len(wantSrc) {
		t.Fatalf("listing src is %+v", src.Entries)
	}
	for i, want := range wantSrc {
		entry := src.Entries[i]
		if entry.Name != want.Name || entry.Kind != want.Kind || entry.Generated != want.Generated || entry.Reserved != want.Reserved {
			t.Errorf("src entry %d is %+v, want %+v", i, entry, want)
		}
	}
	if got := size(src.Entries[1]); got != len(sourceText) {
		t.Errorf("src/main.py's size is %d, want %d", got, len(sourceText))
	}
	// The same file the source endpoint reads, listed.
	if read := sourceFileFrom(t, tree.readSource(t, "src/main.py")); string(read.Sha256) == "" || read.Text != sourceText {
		t.Errorf("the listed main.py reads as %+v", read)
	}

	generated := filesOf(t, tree.listFiles(t, "generated"))
	if len(generated.Entries) != 1 || !generated.Entries[0].Generated || generated.Entries[0].Name != "main.py" {
		t.Errorf("listing generated is %+v", generated)
	}

	// A root that is itself the pipeline is addressed with no directory.
	single := filepath.Join(tree.home, "single")
	mustMkdir(t, filepath.Join(single, "src"))
	if err := os.WriteFile(filepath.Join(single, "pipeline.yaml"), []byte(minimalPipeline), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(single, "src", "a.py"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := tree.roots.Authorize(single); err != nil {
		t.Fatal(err)
	}
	one := filesOf(t, tree.server.do(t, tree.server.allowed(filesPath(url.Values{"root": {single}}))))
	if one.Directory != nil || one.Path != nil || len(one.Entries) != 2 || !one.Entries[0].Reserved {
		t.Errorf("a root pipeline lists as %+v", one)
	}
}

func TestEachFilesRefusalIsItsKind(t *testing.T) {
	t.Parallel()
	tree := newFilesTree(t)
	for path, kind := range map[string]SourceFilesErrorKind{
		"src/main.py":     SourceFilesErrorKindNotDirectory,
		"pipeline.yaml":   SourceFilesErrorKindNotDirectory,
		"link.py":         SourceFilesErrorKindLink,
		"src/gone":        SourceFilesErrorKindNotFound,
		"gone":            SourceFilesErrorKindNotFound,
		"dir-link":        SourceFilesErrorKindLink,
		"dir-link/sub":    SourceFilesErrorKindLink,
		"src/../x":        SourceFilesErrorKindInvalid,
		"src/.env":        SourceFilesErrorKindInvalid,
		"src/":            SourceFilesErrorKindInvalid,
		`src\main.py`:     SourceFilesErrorKindInvalid,
		"src/main.py\x00": SourceFilesErrorKindInvalid,
	} {
		failure := filesFailureOf(t, tree.listFiles(t, path), kind)
		if failure.Reason != nil {
			t.Errorf("%s answered %+v", path, failure)
		}
	}
	query := func(root, directory string) string {
		return filesPath(url.Values{"root": {root}, "directory": {directory}})
	}
	filesFailureOf(t, tree.server.do(t, tree.server.allowed(query(tree.root, "gone"))), SourceFilesErrorKindNotFound)
	filesFailureOf(t, tree.server.do(t, tree.server.allowed(query(filepath.Join(tree.home, "outside"), "orders"))), SourceFilesErrorKindNotAuthorized)
	// A directory that is not a listed pipeline, in an authorized root.
	mustMkdir(t, filepath.Join(tree.root, "plainpipe"))
	filesFailureOf(t, tree.server.do(t, tree.server.allowed(query(tree.root, "plainpipe"))), SourceFilesErrorKindNotFound)

	if err := os.Rename(tree.root, tree.root+"-moved"); err != nil {
		t.Fatal(err)
	}
	failure := filesFailureOf(t, tree.listFiles(t, "src"), SourceFilesErrorKindRootUnavailable)
	opened := pipelinesFailureOf(t, tree.open(t, "orders"), PipelinesErrorKindRootUnavailable)
	if string(*failure.Reason) != string(*opened.Reason) || failure.Message != opened.Message {
		t.Errorf("an unavailable root lists as %+v and opens as %+v", failure, opened)
	}
}

func TestTheFilesQueryTheEndpointWillNotReasonAboutIsInvalid(t *testing.T) {
	t.Parallel()
	tree := newFilesTree(t)
	for name, query := range map[string]url.Values{
		"no root":            {"directory": {"orders"}},
		"an empty root":      {"root": {""}, "directory": {"orders"}},
		"two roots":          {"root": {tree.root, tree.root}, "directory": {"orders"}},
		"two directories":    {"root": {tree.root}, "directory": {"orders", "orders"}},
		"an empty directory": {"root": {tree.root}, "directory": {""}},
		"two paths":          {"root": {tree.root}, "directory": {"orders"}, "path": {"src", "src"}},
		"an empty path":      {"root": {tree.root}, "directory": {"orders"}, "path": {""}},
		"a climb":            {"root": {tree.root}, "directory": {".."}, "path": {"src"}},
		"another parameter":  {"root": {tree.root}, "directory": {"orders"}, "follow": {"1"}},
	} {
		t.Run(name, func(t *testing.T) {
			filesFailureOf(t, tree.server.do(t, tree.server.allowed(filesPath(query))), SourceFilesErrorKindInvalid)
		})
	}
}

// Every kind the schema names has an answer, valid against the schema and
// carrying no path or text.
func TestEveryFilesErrorTheEndpointSendsIsValidAndFixed(t *testing.T) {
	t.Parallel()
	schemas := sourceSchemas(t)
	for kind, failure := range sourceFilesFailures {
		recorded := httptest.NewRecorder()
		writeSourceFilesError(recorded, &catalog.Error{Kind: catalog.ErrorKind(kind), Reason: projectfs.KindChanged})
		if recorded.Code != failure.status {
			t.Errorf("%s answered %d, want %d", kind, recorded.Code, failure.status)
		}
		if err := schemas.listingFailure.Validate(decodeDocument(t, recorded.Body.Bytes())); err != nil {
			t.Errorf("the %s error is not valid: %v", kind, err)
		}
		var answer SourceFilesError
		if err := json.Unmarshal(recorded.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Message != failure.message || !sourcePairingsHold(&answer) {
			t.Errorf("%s answered %+v", kind, answer)
		}
	}
	if len(sourceFilesFailures) != len(enumValues_SourceFilesErrorKind) {
		t.Errorf("there are %d error kinds with an answer, want the schema's %d", len(sourceFilesFailures), len(enumValues_SourceFilesErrorKind))
	}
	for _, kind := range enumValues_SourceFilesErrorKind {
		if _, ok := sourceFilesFailures[SourceFilesErrorKind(kind.(string))]; !ok {
			t.Errorf("the schema's %s has no answer", kind)
		}
	}
	recorded := httptest.NewRecorder()
	writeSourceFilesError(recorded, os.ErrPermission)
	if recorded.Code != http.StatusInternalServerError || strings.Contains(recorded.Body.String(), "permission") {
		t.Errorf("a foreign error answered %d %s", recorded.Code, recorded.Body.String())
	}
}
