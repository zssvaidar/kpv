package runtimecontract

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The table exactly as #89 writes it, spelled here once more on purpose: the
// constants must not drift from the issue.
var wantFields = []string{
	"BOOTSTRAP_SERVERS", "SECURITY_PROTOCOL", "SASL_MECHANISM", "SASL_USERNAME",
	"SASL_PASSWORD", "TLS_CA_CERTIFICATE", "TLS_CLIENT_CERTIFICATE", "TLS_CLIENT_KEY",
}

func TestTheTableIsExactlyEightNamesPerSide(t *testing.T) {
	t.Parallel()
	seen := map[string]Side{}
	for _, side := range []Side{Source, Destination} {
		names := Names(side)
		if len(names) != len(wantFields) {
			t.Fatalf("Names(%s) has %d names, want %d", side, len(names), len(wantFields))
		}
		for i, field := range wantFields {
			want := "KPV_" + string(side) + "_" + field
			if names[i] != want {
				t.Errorf("Names(%s)[%d] = %s, want %s", side, i, names[i], want)
			}
			if !strings.HasPrefix(names[i], ReservedPrefix) {
				t.Errorf("%s does not start with the reserved prefix %s", names[i], ReservedPrefix)
			}
			if other, ok := seen[names[i]]; ok {
				t.Errorf("%s is shared by %s and %s", names[i], other, side)
			}
			seen[names[i]] = side
		}
	}
	if Names("DEAD_LETTER") != nil || Names("") != nil {
		t.Error("Names answers names for a side that is neither SOURCE nor DESTINATION")
	}
	// A caller may change what it was answered without changing the table.
	Names(Source)[0] = "changed"
	if Names(Source)[0] != SourceBootstrapServers {
		t.Error("changing the slice Names answered changed the table")
	}
}

func TestTheExitCodesAreDistinctAndOnlyTheCleanStopIsZero(t *testing.T) {
	t.Parallel()
	codes := map[int]string{}
	for name, code := range map[string]int{
		"ExitStopped": ExitStopped, "ExitConfiguration": ExitConfiguration,
		"ExitStepFailure": ExitStepFailure, "ExitKafkaFailure": ExitKafkaFailure,
	} {
		if other, ok := codes[code]; ok {
			t.Errorf("%s and %s are both %d", name, other, code)
		}
		codes[code] = name
		// 1 and 2 are what Python, Node and a Go panic exit with on their own.
		if code == 1 || code == 2 || code > 125 {
			t.Errorf("%s is %d, which a crash or the shell could also give", name, code)
		}
	}
	if ExitStopped != 0 {
		t.Errorf("ExitStopped = %d, want 0", ExitStopped)
	}
}

func TestTheDefaultConsumerGroupIsKpvAndThePipelineID(t *testing.T) {
	t.Parallel()
	if got := DefaultConsumerGroup("orders"); got != "kpv-orders" {
		t.Errorf("DefaultConsumerGroup(orders) = %q, want kpv-orders", got)
	}
}

// The language versions the page states are the repository's own: Node's
// major from .nvmrc and Go's go directive from agent/go.mod.
func TestThePageStatesTheRepositoryLanguageVersions(t *testing.T) {
	t.Parallel()
	page := readFile(t, "CLAUDE.md")
	nvmrc := strings.TrimSpace(readFile(t, "../../../.nvmrc"))
	major, _, _ := strings.Cut(nvmrc, ".")
	goDirective := regexp.MustCompile(`(?m)^go (\S+)$`).FindStringSubmatch(readFile(t, "../../go.mod"))
	if goDirective == nil {
		t.Fatal("agent/go.mod has no go directive")
	}
	for _, want := range []string{
		"Python " + LowestPython,
		"Node " + major + " ",
		"Go " + goDirective[1] + " ",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("CLAUDE.md does not say %q", want)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
