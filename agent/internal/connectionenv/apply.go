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
	// NetworkMode is the pipeline's runtimeConfiguration.networkMode. Only
	// NetworkDocker changes a value (translate.go).
	NetworkMode NetworkMode
}

// Report is what one Apply did: the .env write's own report, and every
// bootstrap address it wrote differently from how the connection holds it.
type Report struct {
	secrets.Report
	// Translations are the source's then the destination's, each in the
	// connection's order. Empty when no address was changed.
	Translations []Translation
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
	// translations are the bootstrap addresses set holds translated.
	translations []Translation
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
func (m *Mapping) Apply(ctx context.Context, pipelineDir string, plan Plan) (Report, error) {
	sides, err := m.resolve(plan)
	if err != nil {
		return Report{}, err
	}
	if err := reservedByThePipeline(plan, sides); err != nil {
		return Report{}, err
	}

	env, err := m.files.ReadEnv(pipelineDir)
	if err != nil {
		return Report{}, &Error{Kind: KindEnvRefused, Problems: problemsOf(err), cause: err}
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
			return Report{}, &Error{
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

	written, err := m.files.WriteEnv(ctx, pipelineDir, set, remove)
	report := Report{Report: written}
	if err != nil {
		return report, m.writeRefusal(sides, err)
	}
	for _, s := range sides {
		report.Translations = append(report.Translations, s.translations...)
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

// Check answers every refusal the plan's connections and environment
// variable names would cause, and nil when there is none: each side's
// connection, source first, then every name the pipeline reserves, in the
// order the pipeline lists them, also when a side's connection could not be
// resolved. It is Apply's refusals before the .env, without writing: it
// never reads or writes the .env, so it does not report KindBootstrapMissing
// or a user line on a reserved name in that file. Both need the file and
// stay Apply's. Like Apply's, a refusal names the variable, the block and
// the connection, never a value.
func (m *Mapping) Check(plan Plan) []*Error {
	var out []*Error
	sides := make([]side, 0, 2)
	for _, pair := range sidesOf(plan) {
		resolved, err := m.resolveSide(pair.which, pair.block, plan.NetworkMode)
		if err != nil {
			out = append(out, err)
		}
		sides = append(sides, resolved)
	}
	out = append(out, reservedNames(plan, sides)...)
	return out
}

// sidePlan is one block of a plan with the side it is on.
type sidePlan struct {
	which runtimecontract.Side
	block Block
}

// sidesOf answers the plan's two blocks, source first.
func sidesOf(plan Plan) []sidePlan {
	return []sidePlan{
		{runtimecontract.Source, plan.Source},
		{runtimecontract.Destination, plan.Destination},
	}
}

// resolve turns each block into its side's variables. A name the store does
// not have stops it with nothing written for either side, and no value a user
// set by hand stands in for the connection.
func (m *Mapping) resolve(plan Plan) ([]side, error) {
	out := make([]side, 0, 2)
	for _, pair := range sidesOf(plan) {
		resolved, err := m.resolveSide(pair.which, pair.block, plan.NetworkMode)
		if err != nil {
			// A nil *Error is not a nil error, so only a refusal is
			// returned as one.
			return nil, err
		}
		out = append(out, resolved)
	}
	return out, nil
}

// resolveSide turns one block into its side's variables. The side it answers
// always carries the block and, for a known side, its names, also with a
// refusal, so a caller can still say which names the side reserves.
func (m *Mapping) resolveSide(which runtimecontract.Side, block Block, mode NetworkMode) (side, *Error) {
	names, ok := namesOf(which)
	resolved := side{side: which, block: block, names: names, set: map[string]secrets.Secret{}}
	if !ok {
		return resolved, &Error{Kind: KindUnknownSide}
	}
	if block.Connection != "" {
		connection, found := m.store.Get(block.Connection)
		if !found {
			return resolved, &Error{
				Kind: KindConnectionNotFound, BlockID: block.ID, Connection: block.Connection,
			}
		}
		values, translations, err := VariablesIn(mode, which, connection)
		if err != nil {
			var own *Error
			if !errors.As(err, &own) {
				own = &Error{Kind: KindInvalidValue, cause: err}
			}
			own.BlockID = block.ID
			own.Connection = block.Connection
			return resolved, own
		}
		for index := range translations {
			translations[index].BlockID = block.ID
		}
		resolved.set, resolved.translations = values, translations
	}
	for _, name := range names.all() {
		if _, written := resolved.set[name]; !written {
			resolved.remove = append(resolved.remove, name)
		}
	}
	return resolved, nil
}

// reservedByThePipeline refuses a pipeline that lists one of the table's
// names in runtimeConfiguration.environmentVariableNames. The KPV_ prefix is
// the tool's, so the mapping does not resolve such a name; naming it as a
// pre-deploy finding is #36's.
func reservedByThePipeline(plan Plan, sides []side) error {
	if found := reservedNames(plan, sides); len(found) > 0 {
		return found[0]
	}
	return nil
}

// reservedNames answers a refusal for every one of the table's names the
// pipeline lists, in the order the pipeline lists them. It needs only each
// side's names and block, which resolveSide sets also when it refuses.
func reservedNames(plan Plan, sides []side) []*Error {
	owner := map[string]side{}
	for _, s := range sides {
		for _, name := range s.names.all() {
			if name != "" {
				owner[name] = s
			}
		}
	}
	var out []*Error
	for _, name := range plan.EnvironmentVariableNames {
		if s, reserved := owner[name]; reserved {
			out = append(out, &Error{
				Kind: KindReservedName, BlockID: s.block.ID, Connection: s.block.Connection, Variable: name,
			})
		}
	}
	return out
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
