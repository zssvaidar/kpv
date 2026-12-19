// Structural tests: which packages this one may use, which may use it, and
// the isolation properties a response cannot show. They read the non-test
// source, because none of them is observable from behaviour — a replay
// that never contacts a broker looks exactly like one that was never asked
// to.

package replay

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// agentPackages are the agent packages this one may use. Replay opens a
// pipeline through the catalog, reads its model, resolves its expressions,
// and carries a root's unavailability reason; nothing else.
var agentPackages = map[string]string{
	module + "/internal/catalog":    "../catalog",
	module + "/internal/expression": "../expression",
	module + "/internal/pipeline":   "../pipeline",
	module + "/internal/projectfs":  "../projectfs",
}

// Nothing here reaches a file, a process or the network: every file a
// replay could want is already behind the catalog, and nothing here starts
// or dials anything.
func TestThisPackageImportsOnlyTheCatalogModelAndEvaluator(t *testing.T) {
	t.Parallel()
	banned := map[string]string{
		"os":            "it reaches no file",
		"io/fs":         "it reaches no file",
		"io/ioutil":     "it reaches no file",
		"path/filepath": "it reaches no file",
		"embed":         "it embeds nothing",
		"os/exec":       "it starts no process",
		"syscall":       "it starts no process",
		"net":           "it opens no connection",
		"net/http":      "it opens no connection",
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if _, allowed := agentPackages[path]; strings.HasPrefix(path, module) && !allowed {
			t.Errorf("internal/replay imports %s", path)
		}
		if why, forbidden := banned[path]; forbidden {
			t.Errorf("internal/replay imports %s, and %s", path, why)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/replay imports %s, which is not the standard library", path)
		}
	}
	for path := range agentPackages {
		if !found[path] {
			t.Errorf("internal/replay no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// The isolation property this issue promises, held by construction: a
// replay cannot produce to a destination, join a consumer group or commit
// an offset, because no Kafka client exists anywhere it can reach. There
// is nothing to assert against at run time — #26's control-group assertion
// needs a broker to have been spoken to — so the assertion is that neither
// this package nor anything it imports names a Kafka client, a stored
// connection, or the contract package that spells the default consumer
// group and the KPV_ variables.
func TestNoKafkaClientOrConsumerGroupIsReachableFromThisPackage(t *testing.T) {
	t.Parallel()
	forbidden := map[string]string{
		module + "/internal/runtimecontract": "spells the default consumer group and the KPV_ variables",
		module + "/internal/connections":     "reads stored connections with their credentials",
		module + "/internal/connectionenv":   "maps a connection onto the KPV_ variables",
		module + "/internal/sample":          "holds a broker client",
	}
	directories := map[string]string{"internal/replay": "."}
	for path, directory := range agentPackages {
		directories[strings.TrimPrefix(path, module+"/")] = directory
	}
	for name, directory := range directories {
		for path := range sourcetest.Imports(t, directory) {
			if strings.Contains(path, "franz-go") || strings.Contains(path, "kafka") || strings.Contains(path, "sarama") {
				t.Errorf("%s imports %s, so a replay could reach a broker", name, path)
			}
			if why, banned := forbidden[path]; banned {
				t.Errorf("%s imports %s, which %s", name, path, why)
			}
		}
	}
}

// Only httpapi (which holds a *Store) and cmd/agent (which wires one) may
// import this package: it sits above the catalog it opens pipelines
// through, so no lower package may reach it.
func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{
		"../projectfs", "../pipeline", "../catalog", "../codegen", "../expression",
		"../runtimecontract", "../secrets", "../channel", "../connections", "../process",
		"../deploy", "../generated", "../sample",
	} {
		if sourcetest.Imports(t, directory)[module+"/internal/replay"] {
			t.Errorf("%s imports internal/replay", directory)
		}
	}
}
