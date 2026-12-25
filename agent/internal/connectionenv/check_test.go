// Check: Apply's refusals before the .env, answered all at once and without
// reaching the .env at all.

package connectionenv

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// noFiles is an EnvFiles that fails the test on any call: Check must never
// reach the .env.
type noFiles struct{ t *testing.T }

func (n noFiles) ReadEnv(string) (secrets.Env, error) {
	n.t.Error("Check read the .env")
	return secrets.Env{}, nil
}

func (n noFiles) WriteEnv(context.Context, string, map[string]secrets.Secret, []string) (secrets.Report, error) {
	n.t.Error("Check wrote the .env")
	return secrets.Report{}, nil
}

// lineFeedStore holds one record no create would store: a password with a
// line feed, the canary on both sides of it.
func lineFeedStore() Store {
	return &oneConnection{connection: connections.Connection{
		Name: "broken", BootstrapServers: []string{"b:9092"},
		SecurityProtocol: connections.ProtocolSASLPlaintext, SASLMechanism: "PLAIN",
		SASLUsername: "orders", SASLPassword: secretPointer(knownPassword + "\n" + otherPassword),
	}}
}

// plaintextStore holds one PLAINTEXT connection named name.
func plaintextStore(name string) Store {
	return &oneConnection{connection: connections.Connection{
		Name: name, BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolPlaintext,
	}}
}

// checkCase is one plan over one store, and what Check answers for it.
type checkCase struct {
	what  string
	store Store
	plan  Plan
	want  []*Error
}

func checkCases(t *testing.T) []checkCase {
	source, destination := sourceNames(t), destinationNames(t)
	return []checkCase{
		{
			what:  "a good plan",
			store: plaintextStore("cluster"),
			plan: Plan{
				Source:                   Block{ID: "orders", Connection: "cluster"},
				Destination:              Block{ID: "billing", Connection: "cluster"},
				EnvironmentVariableNames: []string{"DATABASE_URL"},
			},
		},
		{
			what:  "a block with no connection",
			store: plaintextStore("cluster"),
			plan: Plan{
				Source:      Block{ID: "orders"},
				Destination: Block{ID: "billing", Connection: "cluster"},
			},
		},
		{
			what:  "an unknown connection on both sides",
			store: plaintextStore("cluster"),
			plan: Plan{
				Source:      Block{ID: "orders", Connection: "gone"},
				Destination: Block{ID: "billing", Connection: "missing"},
			},
			want: []*Error{
				{Kind: KindConnectionNotFound, BlockID: "orders", Connection: "gone"},
				{Kind: KindConnectionNotFound, BlockID: "billing", Connection: "missing"},
			},
		},
		{
			what:  "a password with a line feed",
			store: lineFeedStore(),
			plan: Plan{
				Source:      Block{ID: "orders", Connection: "broken"},
				Destination: Block{ID: "billing"},
			},
			want: []*Error{{
				Kind: KindInvalidValue, BlockID: "orders", Connection: "broken", Variable: source.saslPassword,
				Reason: "the value holds a line feed, a carriage return or a NUL byte, which one environment variable cannot carry",
			}},
		},
		{
			what:  "two reserved names, one per side",
			store: plaintextStore("cluster"),
			plan: Plan{
				Source:      Block{ID: "orders", Connection: "cluster"},
				Destination: Block{ID: "billing", Connection: "cluster"},
				EnvironmentVariableNames: []string{
					destination.saslUsername, "DATABASE_URL", source.bootstrapServers,
				},
			},
			want: []*Error{
				{Kind: KindReservedName, BlockID: "billing", Connection: "cluster", Variable: destination.saslUsername},
				{Kind: KindReservedName, BlockID: "orders", Connection: "cluster", Variable: source.bootstrapServers},
			},
		},
		{
			what:  "two reserved names and an unknown source connection",
			store: plaintextStore("cluster"),
			plan: Plan{
				Source:      Block{ID: "orders", Connection: "gone"},
				Destination: Block{ID: "billing", Connection: "cluster"},
				EnvironmentVariableNames: []string{
					source.saslPassword, destination.bootstrapServers,
				},
			},
			want: []*Error{
				{Kind: KindConnectionNotFound, BlockID: "orders", Connection: "gone"},
				{Kind: KindReservedName, BlockID: "orders", Connection: "gone", Variable: source.saslPassword},
				{Kind: KindReservedName, BlockID: "billing", Connection: "cluster", Variable: destination.bootstrapServers},
			},
		},
	}
}

// Check answers each case's refusals in order, source, destination, then
// the reserved names, and never reaches the .env.
func TestCheckAnswersEveryRefusalWithoutTheEnv(t *testing.T) {
	t.Parallel()
	for _, c := range checkCases(t) {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			got := New(c.store, noFiles{t}).Check(c.plan)
			if len(got) != len(c.want) {
				t.Fatalf("answered %d refusals, want %d: %v", len(got), len(c.want), got)
			}
			if c.want == nil && got != nil {
				t.Errorf("answered a non-nil empty list")
			}
			for i := range c.want {
				if !reflect.DeepEqual(got[i], c.want[i]) {
					t.Errorf("refusal %d is %#v, want %#v", i, got[i], c.want[i])
				}
			}
		})
	}
}

// The value of a refused password appears in no part of the error Check
// answers.
func TestCheckQuotesNoValue(t *testing.T) {
	t.Parallel()
	got := New(lineFeedStore(), noFiles{t}).Check(Plan{
		Source:      Block{ID: "orders", Connection: "broken"},
		Destination: Block{ID: "billing", Connection: "broken"},
	})
	if len(got) != 2 {
		t.Fatalf("answered %v", got)
	}
	for _, err := range got {
		for _, text := range []string{
			err.Error(), fmt.Sprint(err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err),
			err.Reason, err.Variable, err.BlockID, err.Connection,
		} {
			if mentions(text, knownPassword) || mentions(text, otherPassword) {
				t.Errorf("the password appears in %q", text)
			}
		}
	}
}

// With a real project, the directory is the same before and after Check,
// with and without an .env.
func TestCheckLeavesTheProjectAsItWas(t *testing.T) {
	t.Parallel()
	for _, existing := range []string{"", "HAND=mine\n"} {
		t.Run(fmt.Sprintf("env %q", existing), func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			if existing != "" {
				p.writeEnvFile(t, existing)
			}
			p.create(t, saslSSL(t, "stored", knownPassword))
			before := sourcetest.Snapshot(t, p.root)
			for _, c := range checkCases(t) {
				p.mapping.Check(c.plan)
			}
			p.mapping.Check(Plan{
				Source:                   Block{ID: "orders", Connection: "stored"},
				Destination:              Block{ID: "billing"},
				EnvironmentVariableNames: []string{sourceNames(t).saslPassword},
			})
			if after := sourcetest.Snapshot(t, p.root); !reflect.DeepEqual(before, after) {
				t.Errorf("the project changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}
