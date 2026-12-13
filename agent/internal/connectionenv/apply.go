package connectionenv

import (
	"context"
	"errors"
	"sort"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// Store is the in-process read of one connection with its credentials:
// *connections.Store (#24). Get matches the name exactly, as a pipeline's
// reference does.
type Store interface {
	Get(name string) (connections.Connection, bool)
}

// EnvFiles is the merged .env read and write at a pipeline root:
// *secrets.Files (#23). Every file this package reaches, it reaches through
// here, so the path guard (#6) covers all of it.
type EnvFiles interface {
	ReadEnv(dir string) (secrets.Env, error)
	WriteEnv(ctx context.Context, dir string, set map[string]secrets.Secret, remove []string) (secrets.Report, error)
}

// Block is one Kafka block as this mapping needs it: its id, for a message,
// and the connection name it holds, "" when it names none. Deploy fills it
// from a pipeline's source and destination block, which is why this package
// does not import internal/pipeline.
type Block struct {
	ID         string
	Connection string
}

// Plan is one pipeline's two sides, and what its runtime configuration asks
// for.
type Plan struct {
	Source      Block
	Destination Block
	// EnvironmentVariableNames is the pipeline's
	// runtimeConfiguration.environmentVariableNames. A name reserved by
	// #89's table is refused here and never resolved; which of them is a
	// pre-deploy finding is #36's.
	EnvironmentVariableNames []string
}

// Mapping turns the connections a pipeline's blocks name into the pipeline's
// .env entries.
type Mapping struct {
	store Store
	files EnvFiles
}

// New returns a Mapping over the connection store and the .env writer.
func New(store Store, files EnvFiles) *Mapping {
	return &Mapping{store: store, files: files}
}

// side is what one block's connection became.
type side struct {
	side  runtimecontract.Side
	block Block
	names sideNames
	// set is the variables to write, empty for a block with no connection.
	set map[string]secrets.Secret
	// remove is the side's reserved names that are not in set: what a
	// previous deploy may have written and this one does not.
	remove []string
}

// Apply resolves each side's connection separately and writes both sides'
// variables into the pipeline's .env through the merged write, in one write
// with the names it does not set listed to remove, so a connection that was
// taken away or swapped leaves nothing of the deploy before it behind and
// user entries are left alone.
//
// It writes nothing and answers an *Error when a block names a connection
// the store does not have, when a block names none and no bootstrap variable
// for its side survives the write (a hand-set line outside the marker block
// with a value: the entry a previous deploy wrote inside the block is one
// this write removes, and an empty hand-set value is none), when a value
// cannot be put in one variable, or when the pipeline reserves one of the
// names — except for one reserved-name refusal, found by reading the .env
// back after the merged write: a user entry outside the block on a name
// this mapping only removes. That refusal has already written this
// deploy's own credentials to the gitignored .env, and Apply answers both
// the write's Report and the *Error. Deploy stops on any of those before
// it builds anything. A refusal names the variable, the block and the
// connection, never a value.
func (m *Mapping) Apply(ctx context.Context, pipelineDir string, plan Plan) (secrets.Report, error) {
	sides, err := m.resolve(plan)
	if err != nil {
		return secrets.Report{}, err
	}
	if err := reservedByThePipeline(plan, sides); err != nil {
		return secrets.Report{}, err
	}

	env, err := m.files.ReadEnv(pipelineDir)
	if err != nil {
		return secrets.Report{}, &Error{Kind: KindEnvRefused, Problems: problemsOf(err), cause: err}
	}
	for _, s := range sides {
		// A side with no connection keeps whatever the user set by hand, and
		// needs at least the bootstrap variable to start at all. Judged on
		// what survives this write: a user line outside the marker block,
		// which the merged write never touches. The entry a previous deploy
		// wrote inside the block does not count, because this write removes
		// it with the rest of that side's names; counting it would let
		// removing a connection succeed with no bootstrap variable left.
		if s.block.Connection == "" && !handSet(env, s.names.bootstrapServers) {
			return secrets.Report{}, &Error{
				Kind: KindBootstrapMissing, BlockID: s.block.ID, Variable: s.names.bootstrapServers,
			}
		}
	}

	set := map[string]secrets.Secret{}
	var remove []string
	for _, s := range sides {
		for name, value := range s.set {
			set[name] = value
		}
		remove = append(remove, s.remove...)
	}
	sort.Strings(remove)

	report, err := m.files.WriteEnv(ctx, pipelineDir, set, remove)
	if err != nil {
		return report, m.writeRefusal(sides, err)
	}
	if err := m.userLineOnARemovedName(pipelineDir, sides); err != nil {
		return report, err
	}
	return report, nil
}

// handSet reports whether key has a hand-set value that survives a merged
// write: a user line outside the marker block holding a value. Entries
// inside the block are the tool's own and this write rewrites that block, so
// they say nothing about what is left afterwards. An empty value is no
// value, and with several user lines the last is the one a reader uses, as
// the secrets package warns for a duplicated key.
func handSet(env secrets.Env, key string) bool {
	present := false
	for _, entry := range env.Entries {
		if entry.Key == key && !entry.InBlock {
			present = !secretIsEmpty(entry.Value)
		}
	}
	return present
}

// resolve turns each block into its side's variables. A name the store does
// not have stops it with nothing written for either side, and no value a user
// set by hand stands in for the connection.
func (m *Mapping) resolve(plan Plan) ([]side, error) {
	out := make([]side, 0, 2)
	for _, pair := range []struct {
		which runtimecontract.Side
		block Block
	}{
		{runtimecontract.Source, plan.Source},
		{runtimecontract.Destination, plan.Destination},
	} {
		names, ok := namesOf(pair.which)
		if !ok {
			return nil, &Error{Kind: KindUnknownSide}
		}
		resolved := side{side: pair.which, block: pair.block, names: names, set: map[string]secrets.Secret{}}
		if pair.block.Connection != "" {
			connection, found := m.store.Get(pair.block.Connection)
			if !found {
				return nil, &Error{
					Kind: KindConnectionNotFound, BlockID: pair.block.ID, Connection: pair.block.Connection,
				}
			}
			values, err := Variables(pair.which, connection)
			if err != nil {
				var own *Error
				if errors.As(err, &own) {
					own.BlockID = pair.block.ID
					own.Connection = pair.block.Connection
				}
				return nil, err
			}
			resolved.set = values
		}
		for _, name := range names.all() {
			if _, written := resolved.set[name]; !written {
				resolved.remove = append(resolved.remove, name)
			}
		}
		out = append(out, resolved)
	}
	return out, nil
}

// reservedByThePipeline refuses a pipeline that lists one of the table's
// names in runtimeConfiguration.environmentVariableNames. The KPV_ prefix is
// the tool's, so the mapping does not resolve such a name; naming it as a
// pre-deploy finding is #36's.
func reservedByThePipeline(plan Plan, sides []side) error {
	owner := map[string]side{}
	for _, s := range sides {
		for _, name := range s.names.all() {
			owner[name] = s
		}
	}
	for _, name := range plan.EnvironmentVariableNames {
		if s, reserved := owner[name]; reserved {
			return &Error{
				Kind: KindReservedName, BlockID: s.block.ID, Connection: s.block.Connection, Variable: name,
			}
		}
	}
	return nil
}

// writeRefusal turns a refused write into this package's error. A key a user
// line outside the marker block already sets is the reserved-name refusal
// (#23's KindSetOutsideBlock), which is how a user entry is found before
// anything is written; every other problem is carried as it is.
func (m *Mapping) writeRefusal(sides []side, err error) error {
	var refused *secrets.Error
	if errors.As(err, &refused) {
		for _, problem := range refused.Problems {
			if problem.Kind != secrets.KindSetOutsideBlock {
				continue
			}
			for _, s := range sides {
				if _, mine := s.set[problem.Key]; mine {
					return &Error{
						Kind: KindReservedName, BlockID: s.block.ID, Connection: s.block.Connection,
						Variable: problem.Key, Problems: refused.Problems, cause: err,
					}
				}
			}
		}
	}
	return &Error{Kind: KindEnvRefused, Problems: problemsOf(err), cause: err}
}

// userLineOnARemovedName finds the other half of the reserved-name rule: one
// of a connected side's names that the mapping did not set, and so listed to
// remove, but that the .env still holds after the write. The block now holds
// exactly what was set, so such an entry is a user line outside it, and it is
// read back after the write to find it there; nothing of the user's was
// changed either way, because a remove never touches a user line.
func (m *Mapping) userLineOnARemovedName(pipelineDir string, sides []side) error {
	var connected []side
	for _, s := range sides {
		if s.block.Connection != "" {
			connected = append(connected, s)
		}
	}
	if len(connected) == 0 {
		return nil
	}
	env, err := m.files.ReadEnv(pipelineDir)
	if err != nil {
		return &Error{Kind: KindEnvRefused, Problems: problemsOf(err), cause: err}
	}
	present := map[string]bool{}
	for _, entry := range env.Entries {
		present[entry.Key] = true
	}
	for _, s := range connected {
		for _, name := range s.remove {
			if present[name] {
				return &Error{
					Kind: KindReservedName, BlockID: s.block.ID, Connection: s.block.Connection, Variable: name,
				}
			}
		}
	}
	return nil
}

func problemsOf(err error) []secrets.Problem {
	var refused *secrets.Error
	if errors.As(err, &refused) {
		return refused.Problems
	}
	return nil
}
