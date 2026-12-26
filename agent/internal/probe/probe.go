// Package probe runs the containerized Kafka connectivity check (#25). It
// builds one small image from #20's pinned Python base, runs it once per
// request with the stored connection supplied through a 0600 env file, and
// answers the fixed result connection.schema.json describes. It is the only
// package besides internal/deploy that runs Docker through a template entry,
// and it never builds an argument list itself: every docker call goes through
// process.RunProbe and its validated {tag}, {context}, {container} and
// {envfile} slots.
//
// The probe is canonical, not per-language: a connection has no language, so
// it uses the Python runtime's confluent-kafka (the same librdkafka the
// TypeScript runtime carries). The Go runtime uses franz-go, a different
// stack, so the result says which client made the check rather than implying
// it predicts every deploy. Read probe/CLAUDE.md for the failure table, the
// cache rule and the bounds.
package probe

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/process"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// ScratchDirectoryName is the private scratch directory the probe's build
// context and env files live in, beside the roots store. The agent opens it
// once at startup.
const ScratchDirectoryName = "probe"

// The names inside the scratch directory. A name is one plain name; the env
// file's carries the container's own twelve random hex digits, so concurrent
// checks never share one.
const (
	buildContextName = "build"
	envFilePrefix    = "probe-"
	envFileSuffix    = ".env"
)

// The two files the build context holds, both embedded and both written by
// projectfs.PrivateScratch. The Dockerfile is what makes the image; probe.py
// is the script the container reads from stdin.
const (
	dockerfileName = "Dockerfile"
	scriptName     = "probe.py"
)

// The whole-run bound, build excluded, and the bound on the forced removal
// that follows every path, including a timeout or a canceled request. The
// process table's DockerRunProbe entry is the 45-second backstop behind the
// first; the second is a daemon call, not a probe.
const (
	RunTimeout     = 30 * time.Second
	RemovalTimeout = 30 * time.Second
)

// CheckedWith is what every result says it was checked with. It states the
// limit honestly: the Python and TypeScript runtimes share librdkafka, and a
// Go runtime does not.
const CheckedWith = "confluent-kafka 2.16.2 (librdkafka 2.16.0), Python; the Go runtime uses franz-go, which this check does not predict"

// TopicState is what broker metadata says about the requested topic.
type TopicState string

// The two topic states, as connection.schema.json fixes them.
const (
	TopicPresent TopicState = "present"
	TopicMissing TopicState = "missing"
)

// Failure is one failed check in fixed words.
type Failure struct {
	Kind    FailureKind
	Message string
}

// Result is the answer to a check that ran, whether or not it reached a
// broker. Topic is "" when the request named no topic or metadata could not
// be read; Failure is nil exactly when the check fully succeeded.
type Result struct {
	Reachable     bool
	Authenticated bool
	Topic         TopicState
	Failure       *Failure
	CheckedWith   string
	// Advertised is, only with FailureAdvertisedListener, the addresses the
	// broker advertised that the container could not reach: one to
	// MaxAdvertised host:port strings, each matching the schema's
	// advertisedAddress. nil when the script could not read them.
	Advertised []string
	// ReachableFromHost is, only with FailureDNS and FailureTimeout answered
	// by the script itself, whether a bootstrap address accepted a TCP
	// connection from this computer. nil when it was not asked.
	ReachableFromHost *bool
}

// ErrorKind is why a check never ran. A check that ran answers a Result even
// when it failed; these are the route-level refusals around it.
type ErrorKind string

// The route-level refusals.
const (
	KindInvalid       ErrorKind = "invalid"
	KindNotFound      ErrorKind = "notFound"
	KindPrerequisites ErrorKind = "prerequisites"
	KindIO            ErrorKind = "io"
)

// Error is every error Probe returns.
type Error struct {
	Kind ErrorKind
	// Sentences is one fixed prerequisite sentence per unavailable tool, for
	// KindPrerequisites; nil otherwise.
	Sentences []string
}

func (e *Error) Error() string { return "probe: " + string(e.Kind) }

// KindOf is the kind of an Error, and io for anything else.
func KindOf(err error) ErrorKind {
	var refused *Error
	if errors.As(err, &refused) {
		return refused.Kind
	}
	return KindIO
}

// connectionStore is the in-process read the probe needs: a stored connection
// with its credentials. *connections.Store is the production one.
type connectionStore interface {
	Get(name string) (connections.Connection, bool)
}

// dockerClient is the four validated process entries the probe uses. The
// production implementation is processDocker; a test supplies a fake.
type dockerClient interface {
	ImagePresent(ctx context.Context, tag string) (bool, error)
	BuildImage(ctx context.Context, tag, contextDirectory string) error
	Run(ctx context.Context, slots process.ProbeSlots, stdin []byte) (process.Output, error)
	Remove(ctx context.Context, slots process.ProbeSlots) error
}

// Options configures a Runner. Every field is optional; the zero value is
// what the agent uses.
type Options struct {
	// Logger receives kind-only events: a probe's failure, a removal that
	// did not succeed, a build that did not succeed. No stderr, slot value
	// or credential reaches it. A nil Logger discards everything.
	Logger *slog.Logger
	// Docker is the process layer. A nil value is the real one.
	Docker dockerClient
	// Check reports the prerequisites. A nil value is prereq.Check.
	Check func(context.Context) prereq.Report
	// Random is where container names come from. A nil value is crypto/rand.
	Random io.Reader
	// HostReach answers whether one of the addresses accepts a TCP
	// connection from this computer. A nil value is reachableFromHost.
	HostReach func(ctx context.Context, addresses []string) bool
}

// Runner runs connectivity checks for one agent session. It caches one built
// image per content hash, serializes builds, and keeps the set of container
// names it is using so two concurrent checks never share one even if a
// random source repeats itself.
type Runner struct {
	store   connectionStore
	scratch *projectfs.PrivateScratch
	logger  *slog.Logger
	docker  dockerClient
	check   func(context.Context) prereq.Report
	random  io.Reader
	reach   func(context.Context, []string) bool

	buildMutex sync.Mutex
	nameMutex  sync.Mutex
	inFlight   map[string]bool
}

// New builds a Runner over the connection store and the private scratch
// directory. A nil scratch means the agent has no private place to write, so
// every check refuses rather than writing anywhere else.
func New(store *connections.Store, scratch *projectfs.PrivateScratch, options Options) *Runner {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	docker := options.Docker
	if docker == nil {
		docker = processDocker{}
	}
	check := options.Check
	if check == nil {
		check = prereq.Check
	}
	random := options.Random
	if random == nil {
		random = rand.Reader
	}
	reach := options.HostReach
	if reach == nil {
		reach = reachableFromHost
	}
	return &Runner{
		store:    store,
		scratch:  scratch,
		logger:   logger,
		docker:   docker,
		check:    check,
		random:   random,
		reach:    reach,
		inFlight: map[string]bool{},
	}
}

// Probe runs one check of the stored connection name, asking about topic when
// it is not empty. It validates the topic itself, fails closed on anything it
// cannot map, and removes the container on every path after it was made.
func (r *Runner) Probe(ctx context.Context, name, topic string) (Result, error) {
	if topic != "" && !plainTopic(topic) {
		return Result{}, &Error{Kind: KindInvalid}
	}
	if r.store == nil {
		return Result{}, &Error{Kind: KindIO}
	}
	connection, found := r.store.Get(name)
	if !found {
		return Result{}, &Error{Kind: KindNotFound}
	}

	// The check answers for docker mode, the default: what a container on
	// Docker's network can reach. A loopback bootstrap address is written as
	// host.docker.internal, as a docker-mode deploy writes it, and the
	// container is given that name (process.DockerRunProbe). A connection
	// belongs to no pipeline, so it has no mode of its own, and host mode is
	// not checked separately. The translations are not in the result. The
	// host attempt below keeps the stored addresses: localhost there means
	// this computer.
	variables, _, err := connectionenv.VariablesIn(connectionenv.NetworkDocker, runtimecontract.Source, connection)
	if err != nil {
		// The record itself cannot be mapped, so no container is started.
		return resultWithFailure(FailureConnectionValues), nil
	}
	if r.scratch == nil {
		return Result{}, &Error{Kind: KindIO}
	}

	report := r.check(ctx)
	dockerEntry, known := report.Entry(prereq.Docker)
	if !known || dockerEntry.Kind != prereq.KindAvailable {
		sentences := []string{}
		if known {
			sentences = append(sentences, dockerEntry.Sentence)
		}
		return Result{}, &Error{Kind: KindPrerequisites, Sentences: sentences}
	}

	tag, err := r.ensureImage(ctx)
	if err != nil {
		return Result{}, err
	}

	container, release, err := r.reserveContainer()
	if err != nil {
		return Result{}, err
	}
	defer release()

	envName := envFilePrefix + strings.TrimPrefix(container, "kpv-probe-") + envFileSuffix
	envFile, err := r.scratch.WriteFile(envName, envBytes(variables, topic))
	if err != nil {
		return Result{}, &Error{Kind: KindIO}
	}
	defer func() {
		if removeErr := r.scratch.Remove(envName); removeErr != nil {
			r.logger.Warn("the probe's env file could not be removed", "kind", string(projectfs.KindOf(removeErr)))
		}
	}()

	runContext, cancel := context.WithTimeout(ctx, RunTimeout)
	output, runErr := r.docker.Run(runContext, process.ProbeSlots{
		Tag: tag, Container: container, EnvFile: envFile,
	}, script)
	cancel()

	// The forced removal is independent of the request's context: a timeout,
	// a canceled request and a failed run all still take the container away.
	r.remove(container)

	if runErr != nil {
		kind := process.KindOf(runErr)
		if kind == process.KindTimedOut || kind == process.KindCanceled {
			return resultWithFailure(FailureTimeout), nil
		}
		r.logger.Warn("the probe container did not finish", "kind", string(kind))
		return Result{}, &Error{Kind: KindIO}
	}
	result, err := resultFromScript(output.Stdout, topic != "")
	if err != nil {
		return Result{}, err
	}
	// Only the script's own dns and timeout mean that no seed answered inside
	// the container; a run that timed out may have reached one. The host is
	// asked about the stored bootstrap addresses alone, never an address a
	// broker sent, and none of them is logged.
	if failed := result.Failure; failed != nil && (failed.Kind == FailureDNS || failed.Kind == FailureTimeout) && ctx.Err() == nil {
		reached := r.reach(ctx, append([]string(nil), connection.BootstrapServers...))
		if ctx.Err() == nil {
			result.ReachableFromHost = &reached
		}
	}
	return result, nil
}

// resultWithFailure is a check that never got a broker answer.
func resultWithFailure(kind FailureKind) Result {
	return Result{Failure: failure(kind), CheckedWith: CheckedWith}
}

// resultFromScript turns the container's one small JSON document into the
// result. Unknown outcomes, an outcome the request did not allow, and a
// document that does not parse are all KindIO: the script is ours, so that is
// a bug rather than a connection's failure.
func resultFromScript(stdout []byte, topicRequested bool) (Result, error) {
	var document scriptResult
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(stdout)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return Result{}, &Error{Kind: KindIO}
	}
	if strings.TrimSpace(string(stdout)) == "" {
		return Result{}, &Error{Kind: KindIO}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Result{}, &Error{Kind: KindIO}
	}
	advertised, valid := advertisedOf(document.Advertised)
	if !valid || (advertised != nil && document.Outcome != "advertisedListener") {
		return Result{}, &Error{Kind: KindIO}
	}
	result := Result{CheckedWith: CheckedWith}
	switch document.Outcome {
	case "ok":
		result.Reachable = true
		result.Authenticated = true
		if topicRequested {
			if document.Topic != string(TopicPresent) {
				return Result{}, &Error{Kind: KindIO}
			}
			result.Topic = TopicPresent
		}
		return result, nil
	case "topicMissing":
		if !topicRequested || document.Topic != string(TopicMissing) {
			return Result{}, &Error{Kind: KindIO}
		}
		result.Reachable = true
		result.Authenticated = true
		result.Topic = TopicMissing
		result.Failure = failure(FailureTopicMissing)
		return result, nil
	}
	kind, known := outcomeKinds[document.Outcome]
	if !known || kind == FailureTopicMissing {
		return Result{}, &Error{Kind: KindIO}
	}
	result.Failure = failure(kind)
	result.Reachable = reachableKinds[kind]
	if kind == FailureAdvertisedListener {
		result.Advertised = advertised
	}
	return result, nil
}

// scriptResult is the container's whole answer. It never carries broker text;
// advertised is checked entry by entry before anything of it is kept.
type scriptResult struct {
	Outcome    string          `json:"outcome"`
	Topic      string          `json:"topic"`
	Advertised json.RawMessage `json:"advertised"`
}

// MaxAdvertised is the most advertised addresses one result carries
// (connection.schema.json probeResult.advertised.maxItems).
const MaxAdvertised = 8

// advertisedAddress is connection.schema.json $defs/advertisedAddress. The
// script applies the same pattern; this is the agent's own check of it.
var advertisedAddress = regexp.MustCompile(`^(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9_](?:[A-Za-z0-9._-]{0,253}[A-Za-z0-9_])?):(?:[1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`)

// advertisedOf reads the script's advertised list: nil when absent, and ok
// false when it is null, empty, longer than MaxAdvertised, or holds an entry
// that is not one advertisedAddress.
func advertisedOf(raw json.RawMessage) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	var entries []string
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 || len(entries) > MaxAdvertised {
		return nil, false
	}
	for _, entry := range entries {
		if len(entry) > 261 || !advertisedAddress.MatchString(entry) {
			return nil, false
		}
	}
	return entries, true
}

// outcomeKinds is the agent-side half of the fixed table: the script's code to
// the schema's failure kind. topicMissing is handled separately because it is
// a reachable, authenticated answer, not a transport failure.
var outcomeKinds = map[string]FailureKind{
	"dns":                FailureDNS,
	"timeout":            FailureTimeout,
	"tls":                FailureTLS,
	"auth":               FailureAuth,
	"advertisedListener": FailureAdvertisedListener,
	"connectionValues":   FailureConnectionValues,
}

// reachableKinds are the failures that still got a broker answer at the
// transport level: TLS got as far as the handshake, auth got a rejection, and
// an advertised-listener failure reached a seed.
var reachableKinds = map[FailureKind]bool{
	FailureTLS:                true,
	FailureAuth:               true,
	FailureAdvertisedListener: true,
}

// ensureImage builds the probe image once per content hash. The inspect is
// the cache check: exit 0 means present, any other outcome means build. The
// lock keeps two first checks from building at once; the second finds the tag
// present after the first finishes.
func (r *Runner) ensureImage(ctx context.Context) (string, error) {
	tag := ImageTag()
	r.buildMutex.Lock()
	defer r.buildMutex.Unlock()

	present, err := r.docker.ImagePresent(ctx, tag)
	if err != nil {
		if ctx.Err() != nil {
			return "", &Error{Kind: KindIO}
		}
		// A failed inspect is not a reason to trust the tag; build it.
		r.logger.Warn("the probe image could not be inspected", "kind", string(process.KindOf(err)))
	}
	if present {
		return tag, nil
	}

	contextDirectory, err := r.scratch.MakeDirectory(buildContextName, map[string][]byte{
		dockerfileName: dockerfile,
		scriptName:     script,
	})
	if err != nil {
		return "", &Error{Kind: KindIO}
	}
	defer func() {
		if removeErr := r.scratch.Remove(buildContextName); removeErr != nil {
			r.logger.Warn("the probe's build context could not be removed", "kind", string(projectfs.KindOf(removeErr)))
		}
	}()
	if err := r.docker.BuildImage(ctx, tag, contextDirectory); err != nil {
		r.logger.Warn("the probe image could not be built", "kind", string(process.KindOf(err)))
		return "", &Error{Kind: KindIO}
	}
	return tag, nil
}

// reserveContainer draws a fresh name and holds it until release. A name
// already in use is drawn again, so even a repeating random source cannot make
// two concurrent checks share one.
func (r *Runner) reserveContainer() (string, func(), error) {
	for attempt := 0; attempt < 16; attempt++ {
		raw := make([]byte, 6)
		if _, err := io.ReadFull(r.random, raw); err != nil {
			return "", nil, &Error{Kind: KindIO}
		}
		name := "kpv-probe-" + hex.EncodeToString(raw)
		r.nameMutex.Lock()
		if !r.inFlight[name] {
			r.inFlight[name] = true
			r.nameMutex.Unlock()
			return name, func() {
				r.nameMutex.Lock()
				delete(r.inFlight, name)
				r.nameMutex.Unlock()
			}, nil
		}
		r.nameMutex.Unlock()
	}
	return "", nil, &Error{Kind: KindIO}
}

// remove forces the container away with a bound of its own, and logs only
// the process kind when it fails.
func (r *Runner) remove(container string) {
	ctx, cancel := context.WithTimeout(context.Background(), RemovalTimeout)
	defer cancel()
	if err := r.docker.Remove(ctx, process.ProbeSlots{Container: container}); err != nil {
		r.logger.Warn("the probe container could not be removed", "kind", string(process.KindOf(err)))
	}
}

// envBytes writes the env file's body: one KEY=value line per variable, in
// name order, plus the requested topic. Values cannot hold a line feed or NUL
// (connectionenv refuses those), and the topic rule refuses one too, so a
// value cannot become a second line. The only Reveal in this package is here.
func envBytes(variables map[string]secrets.Secret, topic string) []byte {
	names := make([]string, 0, len(variables))
	for name := range variables {
		names = append(names, name)
	}
	sort.Strings(names)
	var body strings.Builder
	for _, name := range names {
		body.WriteString(name)
		body.WriteByte('=')
		body.WriteString(variables[name].Reveal())
		body.WriteByte('\n')
	}
	if topic != "" {
		body.WriteString("KPV_PROBE_TOPIC=")
		body.WriteString(topic)
		body.WriteByte('\n')
	}
	return []byte(body.String())
}

// plainTopic is connectionTopic's rule ($defs/connectionTopic, held to
// pipeline.schema.json's kafkaTopic by generation). It is checked here as well
// so a caller inside the agent cannot write a newline into the env file.
func plainTopic(topic string) bool {
	if len(topic) == 0 || len(topic) > 249 {
		return false
	}
	for _, c := range []byte(topic) {
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			continue
		}
		if c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// ImageTag is the probe image's content-hash tag. The hash is over the exact
// Dockerfile and script bytes, so a changed script or base is a new tag and
// the cache check misses.
func ImageTag() string {
	sum := sha256.New()
	sum.Write(dockerfile)
	sum.Write([]byte{0})
	sum.Write(script)
	return "kpv-probe:" + hex.EncodeToString(sum.Sum(nil))[:12]
}

// The embedded build inputs. Both are constants of this package: nothing a
// request carries can enter the context.
//
//go:embed Dockerfile
var dockerfile []byte

//go:embed probe.py
var script []byte

// processDocker is the production dockerClient: every call is one table entry
// through process.RunProbe.
type processDocker struct{}

func (processDocker) ImagePresent(ctx context.Context, tag string) (bool, error) {
	_, err := process.RunProbe(ctx, process.DockerInspectProbe, process.ProbeSlots{Tag: tag}, nil)
	if err == nil {
		return true, nil
	}
	if process.KindOf(err) == process.KindExited {
		return false, nil
	}
	return false, err
}

func (processDocker) BuildImage(ctx context.Context, tag, contextDirectory string) error {
	_, err := process.RunProbe(ctx, process.DockerBuildProbe, process.ProbeSlots{
		Tag: tag, Context: contextDirectory,
	}, nil)
	return err
}

func (processDocker) Run(ctx context.Context, slots process.ProbeSlots, stdin []byte) (process.Output, error) {
	return process.RunProbe(ctx, process.DockerRunProbe, slots, stdin)
}

func (processDocker) Remove(ctx context.Context, slots process.ProbeSlots) error {
	_, err := process.RunProbe(ctx, process.DockerRemoveProbe, slots, nil)
	return err
}
