// Package sample takes a bounded set of live messages from a Kafka topic
// through a stored connection (#26): an agent-side franz-go operation that
// consumes directly from each partition's latest end, with no consumer group,
// no commits and no file written. It is next to the connection-test probe's
// package but shares no execution path with it: the probe (#25) stays a
// containerized Python client, while sampling returns broker message data
// through the API and reads the stored record in-process via the connections
// store, like connectionenv does for deploy (#68).
//
// What may import what is in agent/CLAUDE.md (source_test.go).
package sample

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
)

// The bounds a sample runs under. Every one is enforced here, whatever the
// request asked for, and each is a builder-pinned constant a test may shorten
// through Options (sample/CLAUDE.md records the values and why).
const (
	// DefaultCount is how many messages a sample waits for when the request
	// carries no count.
	DefaultCount = 10
	// MaxCount caps a sample. A request above it is refused invalid, with the
	// cap in the sentence, never silently clamped.
	MaxCount = 100
	// DefaultMaxPayloadBytes caps one payload. A payload longer than it is
	// returned as its first DefaultMaxPayloadBytes bytes, marked truncated
	// with its original length in valueBytes.
	DefaultMaxPayloadBytes = 64 << 10
	// DefaultDeadline bounds a whole sample, metadata included.
	DefaultDeadline = 15 * time.Second
	// DefaultIdleWindow bounds the wait for the next message, counted from
	// the last one received, or from the sample's start when none arrived.
	DefaultIdleWindow = 3 * time.Second
	// DefaultMaxConcurrent bounds samples running at once; the memory a
	// sample can hold is bounded by the other caps, so concurrency is the
	// one unbounded axis and it is the one bounded here. Excess answers busy
	// rather than queueing.
	DefaultMaxConcurrent = 4

	// metadataTopicGrace bounds how long the metadata lookup re-asks before
	// a topic it cannot see is declared missing: a topic created moments
	// before sometimes answers UNKNOWN_TOPIC_OR_PARTITION until the
	// broker's metadata converges, and declaring it missing then would be
	// a lie told confidently. A topic that stays missing answers
	// topicMissing after this grace, well inside the deadline.
	metadataTopicGrace = time.Second

	// fetchMaxBytes and fetchMaxPartitionBytes bound one fetch the client
	// buffers while a sample drains it: transient memory, independent of the
	// count being waited for.
	fetchMaxBytes           = 16 << 20
	fetchMaxPartitionBytes  = 4 << 20
	sampleClientID          = "kpv-sample"
	topicProblemMessage     = "topic must be 1 to 249 letters, digits, dots, underscores or hyphens, and not . or .."
	errTopicMissingInternal = "sample: topic is missing"
)

// topicPattern is schema/connection.schema.json's sampleTopic, which is
// pipeline.schema.json's kafkaTopic.
var topicPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// connectionNamePattern is schema/connection.schema.json's connectionName:
// every stored connection's name matches it, so a name that does not is
// invalid rather than unknown — the same answer the connections endpoints
// give a name their schema refuses.
var connectionNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Getter is the in-process read of a stored connection with its credentials.
// *connections.Store is one; no HTTP handler ever holds a connection with its
// credentials, so the sampler that needs them is the one that reads them.
type Getter interface {
	Get(name string) (connections.Connection, bool)
}

// Options shortens the bounds for a test. The zero value is the documented
// defaults; a field set replaces its constant, and the count cap and timeouts
// a test sets are the ones that sample runs under.
type Options struct {
	DefaultCount    int
	MaxCount        int
	MaxPayloadBytes int
	Deadline        time.Duration
	IdleWindow      time.Duration
	MaxConcurrent   int
}

// resolved fills every unset bound from its constant.
func (o Options) resolved() Options {
	out := o
	if out.DefaultCount <= 0 {
		out.DefaultCount = DefaultCount
	}
	if out.MaxCount <= 0 {
		out.MaxCount = MaxCount
	}
	if out.MaxPayloadBytes <= 0 {
		out.MaxPayloadBytes = DefaultMaxPayloadBytes
	}
	if out.Deadline <= 0 {
		out.Deadline = DefaultDeadline
	}
	if out.IdleWindow <= 0 {
		out.IdleWindow = DefaultIdleWindow
	}
	if out.MaxConcurrent <= 0 {
		out.MaxConcurrent = DefaultMaxConcurrent
	}
	return out
}

// Request is one sample: the stored connection to sample through, the topic,
// and how many live messages to wait for. A nil Count means the default.
type Request struct {
	Name  string
	Topic string
	Count *int
}

// ErrorKind says why a sample could not be taken. The values are
// schema/connection.schema.json's sampleErrorKind.
type ErrorKind string

// The kinds, which are schema/connection.schema.json's sampleErrorKind.
const (
	KindInvalid            ErrorKind = "invalid"
	KindNotFound           ErrorKind = "notFound"
	KindTopicMissing       ErrorKind = "topicMissing"
	KindDNS                ErrorKind = "dns"
	KindTLS                ErrorKind = "tls"
	KindAuth               ErrorKind = "auth"
	KindAdvertisedListener ErrorKind = "advertisedListener"
	KindTimeout            ErrorKind = "timeout"
	KindBusy               ErrorKind = "busy"
	KindIO                 ErrorKind = "io"
)

// Problem is one way a request is not valid: a JSON Pointer to the field it
// is about and a fixed sentence that quotes no value.
type Problem struct {
	Pointer string
	Message string
}

// Error is a refused sample: a kind, and for invalid the problems. It never
// holds a credential, a broker address or an underlying error's text, so
// printing one cannot leak any of them.
type Error struct {
	Kind     ErrorKind
	Problems []Problem
}

func (e *Error) Error() string { return "sample: " + string(e.Kind) }

// KindOf is the kind of an Error, and io for anything else.
func KindOf(err error) ErrorKind {
	var refused *Error
	if errors.As(err, &refused) {
		return refused.Kind
	}
	return KindIO
}

var errTopicMissing = errors.New(errTopicMissingInternal)

// Sampler samples topics through stored connections. It is safe for
// concurrent use; the semaphore in Options bounds how many samples run at
// once, and each sample is its own client, closed when it ends.
type Sampler struct {
	getter  Getter
	logger  *slog.Logger
	options Options
	sem     chan struct{}
	factory func(connections.Connection) (client, error)
}

// New builds a Sampler reading connections through getter. A nil logger
// discards.
func New(getter Getter, logger *slog.Logger, options Options) *Sampler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	resolved := options.resolved()
	return &Sampler{
		getter:  getter,
		logger:  logger,
		options: resolved,
		sem:     make(chan struct{}, resolved.MaxConcurrent),
		factory: franzFactory,
	}
}

// Bounds are the resolved bounds a Sampler runs under, for a caller that has
// to name the count cap in a sentence of its own.
func (s *Sampler) Bounds() Options { return s.options }

// Sample takes up to the requested number of live messages from the topic,
// starting at each partition's latest end as of the sample's start. An empty
// result with outcome idle means no message arrived during the idle window;
// it does not mean the topic is empty. A sample that ran answers a Result
// and no error, whatever the outcome; a sample that could not run answers an
// *Error.
func (s *Sampler) Sample(ctx context.Context, request Request) (Result, error) {
	problems := requestProblems(request, s.options)
	if len(problems) > 0 {
		return Result{}, s.refuse(request.Name, &Error{Kind: KindInvalid, Problems: problems})
	}
	count := s.options.DefaultCount
	if request.Count != nil {
		count = *request.Count
	}
	if s.getter == nil {
		return Result{}, s.refuse(request.Name, &Error{Kind: KindIO})
	}
	connection, found := s.getter.Get(request.Name)
	if !found {
		return Result{}, s.refuse(request.Name, &Error{Kind: KindNotFound})
	}
	select {
	case s.sem <- struct{}{}:
	default:
		return Result{}, s.refuse(request.Name, &Error{Kind: KindBusy})
	}
	defer func() { <-s.sem }()

	// The overall deadline bounds the whole sample, metadata included, so
	// it is taken here, before the client is built.
	deadlineCtx, cancelDeadline := context.WithTimeout(ctx, s.options.Deadline)
	defer cancelDeadline()

	kafka, err := s.factory(connection)
	if err != nil {
		return Result{}, s.refuse(request.Name, err)
	}
	defer kafka.close()

	partitions, err := kafka.partitions(deadlineCtx, request.Topic)
	if err != nil {
		if errors.Is(err, errTopicMissing) {
			return Result{}, s.refuse(request.Name, &Error{Kind: KindTopicMissing})
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Result{}, s.refuse(request.Name, &Error{Kind: KindTimeout})
		}
		return Result{}, s.refuse(request.Name, &Error{Kind: classify(err)})
	}
	if len(partitions) == 0 {
		return Result{}, s.refuse(request.Name, &Error{Kind: KindTopicMissing})
	}
	kafka.start(request.Topic, partitions)
	return s.consume(ctx, deadlineCtx, kafka, request, count)
}

func (s *Sampler) refuse(connection string, err error) error {
	kind := KindOf(err)
	s.logger.Debug("a sample was refused", "kind", string(kind), "connection", connection)
	var refused *Error
	if errors.As(err, &refused) {
		return refused
	}
	return &Error{Kind: kind}
}

func requestProblems(request Request, options Options) []Problem {
	var problems []Problem
	if !connectionNamePattern.MatchString(request.Name) {
		problems = append(problems, Problem{Pointer: "/name", Message: "name must be a connection name: a letter or digit, then letters, digits, dots, underscores or hyphens, at most 64 characters"})
	}
	if !validTopic(request.Topic) {
		problems = append(problems, Problem{Pointer: "/topic", Message: topicProblemMessage})
	}
	if request.Count != nil && (*request.Count < 1 || *request.Count > options.MaxCount) {
		problems = append(problems, Problem{
			Pointer: "/count",
			Message: "count must be between 1 and " + itoa(options.MaxCount),
		})
	}
	return problems
}

func validTopic(topic string) bool {
	if topic == "." || topic == ".." {
		return false
	}
	if len(topic) == 0 || len(topic) > 249 {
		return false
	}
	return topicPattern.MatchString(topic)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	negative := n < 0
	if negative {
		n = -n
	}
	var digits [20]byte
	at := len(digits)
	for n > 0 {
		at--
		digits[at] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		at--
		digits[at] = '-'
	}
	return string(digits[at:])
}
