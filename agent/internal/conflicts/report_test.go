package conflicts

import (
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

// TestTheReportBlocksOnExactlyAConflictAParseFailureOrAFileNotParsed holds
// Report.Blocked to its comment, outcome by outcome: a conflict or a
// parse-failed finding blocks, and so does any file that is not parsed, while
// an auto-update and a warning never block.
func TestTheReportBlocksOnExactlyAConflictAParseFailureOrAFileNotParsed(t *testing.T) {
	t.Parallel()
	location := catalog.Location{Root: "/r", Directory: "d"}
	for _, kase := range []struct {
		name    string
		state   FileState
		outcome Outcome
		blocked bool
	}{
		{"nothing found", Parsed, "", false},
		{"an auto-update", Parsed, AutoUpdated, false},
		{"a warning", Parsed, Warning, false},
		{"a conflict", Parsed, Conflict, true},
		{"a parse failure finding", Parsed, ParseFailed, true},
		{"a file that does not parse", ParseFailure, "", true},
		{"a file that is gone", Missing, "", true},
	} {
		t.Run(kase.name, func(t *testing.T) {
			t.Parallel()
			file := &snapshot{path: "src/main.go", state: kase.state, findings: []Finding{}}
			if kase.outcome != "" {
				file.findings = append(file.findings, Finding{Outcome: kase.outcome, BlockID: "kafkaSource-1"})
			}
			store := &Store{sessions: map[string]map[string]*snapshot{
				key(location): {
					"src/main.go": file,
					"src/ok.go":   {path: "src/ok.go", state: Parsed, findings: []Finding{}},
				},
			}}
			if got := store.Report(location).Blocked; got != kase.blocked {
				t.Fatalf("Blocked is %v, want %v", got, kase.blocked)
			}
		})
	}
}
