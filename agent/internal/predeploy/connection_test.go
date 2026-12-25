// The connection findings: what connectionenv.Mapping.Check answered,
// each as one connection error, in the order given.

package predeploy

import (
	"context"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

func TestEachConnectionRefusalIsAConnectionError(t *testing.T) {
	t.Parallel()
	variable := runtimecontract.SourceSASLPassword
	cases := []struct {
		what    string
		problem *connectionenv.Error
		block   string
		message string
	}{
		{
			"a connection the agent does not have",
			&connectionenv.Error{Kind: connectionenv.KindConnectionNotFound, BlockID: "orders", Connection: "gone"},
			"orders", messageConnectionNotFound,
		},
		{
			"a value that cannot be used",
			&connectionenv.Error{Kind: connectionenv.KindInvalidValue, BlockID: "orders", Connection: "broken", Variable: variable, Reason: "the value holds a line feed"},
			"orders", messageInvalidValuePrefix + variable,
		},
		{
			"a reserved name",
			&connectionenv.Error{Kind: connectionenv.KindReservedName, BlockID: "billing", Connection: "cluster", Variable: runtimecontract.DestinationBootstrapServers},
			"", "the pipeline lists " + runtimecontract.DestinationBootstrapServers + ", which is reserved for its connections, as an environment variable",
		},
		{
			"any other kind",
			&connectionenv.Error{Kind: connectionenv.KindEnvRefused, BlockID: "orders"},
			"orders", messageConnectionUnchecked,
		},
		{
			"any other kind with no block",
			&connectionenv.Error{Kind: connectionenv.KindUnknownSide},
			"", messageConnectionUnchecked,
		},
		{
			"a variable that is not one of the table's",
			&connectionenv.Error{Kind: connectionenv.KindInvalidValue, BlockID: "orders", Variable: "kpv_source x"},
			"orders", messageConnectionUnchecked,
		},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			findings := Check(context.Background(), Input{
				JSON: []byte(cleanPipeline), ConnectionProblems: []*connectionenv.Error{c.problem},
			})
			if len(findings) != 1 {
				t.Fatalf("want one finding, got %+v", findings)
			}
			got := findings[0]
			if got.Level != LevelError || got.Kind != KindConnection || blockName(got) != c.block || got.Message != c.message {
				t.Fatalf("got %+v, want a connection error on %q: %q", got, c.block, c.message)
			}
			if c.block == "" && got.BlockID != nil {
				t.Errorf("the finding names block %q, want none", *got.BlockID)
			}
		})
	}
}

func TestConnectionFindingsKeepTheOrderGiven(t *testing.T) {
	t.Parallel()
	findings := Check(context.Background(), Input{
		JSON: []byte(cleanPipeline),
		ConnectionProblems: []*connectionenv.Error{
			{Kind: connectionenv.KindConnectionNotFound, BlockID: "source", Connection: "gone"},
			{Kind: connectionenv.KindConnectionNotFound, BlockID: "destination", Connection: "gone"},
			{Kind: connectionenv.KindReservedName, BlockID: "source", Variable: runtimecontract.SourceBootstrapServers},
		},
	})
	if len(findings) != 3 || blockName(findings[0]) != "source" || blockName(findings[1]) != "destination" ||
		findings[2].BlockID != nil {
		t.Fatalf("got %+v", findings)
	}
}
