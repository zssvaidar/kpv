// Runtime status (#35, slice 1): derive whether a pipeline's Compose
// project is running, stopped, failed or unknown, push it on the
// channel's status kind only when it changes, and answer it on the
// status query. Container truth from compose ps always wins; only when
// no container exists do this service's operation record and the
// generated compose.yaml on disk distinguish stopped from neverDeployed.
// Derivation reads only: it runs the read-only ps entry, resolves the
// pipeline directory through the guard and stats one file. It writes
// nothing, mutates no compose project and logs kinds only.

package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/process"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// RuntimeState is the derived runtime state of a pipeline. The values
// are schema/channel.schema.json's RuntimeState (and deploy.schema.json's
// copied DeployRuntimeState).
type RuntimeState string

// The six runtime states.
const (
	StateNeverDeployed RuntimeState = "neverDeployed"
	StateStopped       RuntimeState = "stopped"
	StateRunning       RuntimeState = "running"
	StateRestarting    RuntimeState = "restarting"
	StateFailed        RuntimeState = "failed"
	StateUnknown       RuntimeState = "unknown"
)

// StatusReason is why runtime status is unknown because Docker could not
// be reached. The values mirror prereq's Docker kinds (available and
// missing excluded) and schema/channel.schema.json's StatusReason.
type StatusReason string

// The six status reasons.
const (
	ReasonNotInstalled      StatusReason = "notInstalled"
	ReasonDaemonUnreachable StatusReason = "daemonUnreachable"
	ReasonPermissionDenied  StatusReason = "permissionDenied"
	ReasonFailed            StatusReason = "failed"
	ReasonTimedOut          StatusReason = "timedOut"
	ReasonUnsupported       StatusReason = "unsupported"
)

// RuntimeStatus is one derivation's answer. Reason is empty unless State
// is unknown and Docker could not be reached; ExitCode is nil unless a
// container exited (failed, and stopped by exit). DerivedAt is when this
// derivation ran.
type RuntimeStatus struct {
	State     RuntimeState
	Reason    StatusReason
	ExitCode  *int
	DerivedAt time.Time
}

// Operation names a deploy operation whose outcome the service records
// per location (#33's Down and Recreate call RecordOperation when they
// land).
type Operation string

// The operations whose outcomes are recorded.
const (
	OperationDeploy   Operation = "deploy"
	OperationDown     Operation = "down"
	OperationRecreate Operation = "recreate"
)

// statusInterval is the derivation cadence (#35's builder-pinned 2 s).
// Each tick starts one Docker CLI child for compose ps per recorded
// location whose pipeline has a subscriber at that moment, and none for a
// pipeline nobody watches; that spawn cost (and its 10 s per-entry bound)
// is stated in deploy/CLAUDE.md. The loop also stops on Store.Close.
const statusInterval = 2 * time.Second

// locationRecord is what this service remembers for one pipeline location:
// its pipeline id and last operation outcome (for the no-container state).
// Guarded by Store.mu. The last status published per pipeline lives in
// Store.published, also under Store.mu.
type locationRecord struct {
	pipelineID   string
	hasOperation bool
	operation    Operation
	succeeded    bool
}

// RecordOperation records the outcome of a deploy operation at location:
// Deploy calls it for its up and cleanup down outcomes, and #33's Down
// and Recreate call it when they land. A failed recreate is still a
// record, so a project with no container after one derives stopped, not
// neverDeployed. The record is kept for the store's lifetime; the tick
// derives its location only while its pipeline has a subscriber.
func (s *Store) RecordOperation(location catalog.Location, operation Operation, succeeded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.ensureRecordLocked(location)
	record.hasOperation = true
	record.operation = operation
	record.succeeded = succeeded
}

// ensureRecordLocked returns location's record, creating it when there is
// none. A record is never removed: it is what tells stopped from
// neverDeployed when no container exists. The tick considers every record
// and derives one only while its pipeline has a subscriber. Store.mu must
// be held.
func (s *Store) ensureRecordLocked(location catalog.Location) *locationRecord {
	if s.records == nil {
		s.records = map[catalog.Location]*locationRecord{}
	}
	record, ok := s.records[location]
	if !ok {
		record = &locationRecord{}
		s.records[location] = record
	}
	return record
}

// watch records location's pipeline id without recording an operation, so
// the tick can ask whether that pipeline has a subscriber.
func (s *Store) watch(location catalog.Location, pipelineID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.ensureRecordLocked(location)
	if pipelineID != "" {
		record.pipelineID = pipelineID
	}
}

// Start begins the derivation tick over the recorded locations whose
// pipeline has a subscriber. It is idempotent; Close stops it and waits
// for the running tick to end.
func (s *Store) Start() {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	s.started = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.tickCancel = cancel
	s.tickDone = done
	s.mu.Unlock()

	interval := s.interval
	if interval <= 0 {
		interval = statusInterval
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.statusTick(ctx)
			}
		}
	}()
}

// tickTarget is one recorded location and the pipeline id it was
// recorded with, copied under Store.mu for one tick.
type tickTarget struct {
	location   catalog.Location
	pipelineID string
}

// statusTick derives one status for every recorded location whose pipeline
// has a subscriber and publishes only what changed. The publisher and the
// records are copied under Store.mu, which is released before the
// publisher is asked anything. With no publisher nothing is derived: there
// is nobody to tell. A location whose pipeline id is not known yet, or
// whose pipeline nobody receives right before its turn, is skipped and
// costs no process; the next status request brings it up to date.
func (s *Store) statusTick(ctx context.Context) {
	s.mu.Lock()
	publisher := s.publisher
	targets := make([]tickTarget, 0, len(s.records))
	for location, record := range s.records {
		targets = append(targets, tickTarget{location: location, pipelineID: record.pipelineID})
	}
	s.mu.Unlock()
	if publisher == nil {
		return
	}

	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		if target.pipelineID == "" || !publisher.Subscribed(target.pipelineID) {
			continue
		}
		s.deriveAndNote(ctx, target.location)
	}
}

// deriveForLocation derives status for a location without publishing it:
// Cancel answers the running deploy's snapshot with it, and a location
// that cannot be opened any more is unknown without a reason.
func (s *Store) deriveForLocation(ctx context.Context, location catalog.Location) RuntimeStatus {
	document, err := s.catalog.Open(location)
	if err != nil {
		return stamp(RuntimeStatus{State: StateUnknown})
	}
	return s.deriveStatus(ctx, location, document)
}

// deriveAndNote opens location's pipeline, derives its runtime status and
// notes it (which publishes only a change). A location that cannot be
// opened any more is unknown without a reason, not stale in its old state.
func (s *Store) deriveAndNote(ctx context.Context, location catalog.Location) {
	document, err := s.catalog.Open(location)
	if err != nil {
		s.logger.Debug("a pipeline was not opened for runtime status", "kind", string(fromCatalog(err).Kind))
		runtime := stamp(RuntimeStatus{State: StateUnknown})
		s.noteStatus(location, "", runtime)
		return
	}
	runtime := s.deriveStatus(ctx, location, document)
	if ctx.Err() != nil {
		return
	}
	s.noteStatus(location, string(document.Pipeline.ID), runtime)
}

// noteStatus stores the latest published status for the pipeline and hands
// a changed one to the Publisher. state, reason and exitCode decide change;
// derivedAt does not, so a steady state does not publish every tick.
func (s *Store) noteStatus(location catalog.Location, pipelineID string, runtime RuntimeStatus) {
	s.mu.Lock()
	record := s.ensureRecordLocked(location)
	if pipelineID != "" {
		record.pipelineID = pipelineID
	}
	publisher := s.publisher
	id := record.pipelineID
	if publisher == nil || id == "" {
		s.mu.Unlock()
		return
	}
	if s.published == nil {
		s.published = map[string]RuntimeStatus{}
	}
	if last, ok := s.published[id]; ok && sameRuntime(last, runtime) {
		s.mu.Unlock()
		return
	}
	s.published[id] = cloneRuntime(runtime)
	s.mu.Unlock()
	publisher.PublishStatus(id, runtime)
}

func sameRuntime(a, b RuntimeStatus) bool {
	if a.State != b.State || a.Reason != b.Reason {
		return false
	}
	if (a.ExitCode == nil) != (b.ExitCode == nil) {
		return false
	}
	return a.ExitCode == nil || *a.ExitCode == *b.ExitCode
}

func cloneRuntime(runtime RuntimeStatus) RuntimeStatus {
	if runtime.ExitCode != nil {
		code := *runtime.ExitCode
		runtime.ExitCode = &code
	}
	return runtime
}

func stamp(runtime RuntimeStatus) RuntimeStatus {
	runtime.DerivedAt = time.Now().UTC()
	return runtime
}

// deriveStatus derives one pipeline's runtime status. Container state from
// compose ps wins; without a container the operation record, then the
// generated compose.yaml on disk, distinguishes stopped from neverDeployed.
// Any failure of the derivation itself is unknown (never coerced).
func (s *Store) deriveStatus(ctx context.Context, location catalog.Location, document *catalog.Document) RuntimeStatus {
	dir, err := s.guard.Resolve(document.Dir)
	if err != nil {
		s.logger.Debug("a pipeline directory was not resolved for runtime status", "kind", string(projectfs.KindOf(err)))
		return stamp(RuntimeStatus{State: StateUnknown})
	}
	project := s.projectName(document.Root, document.Directory, string(document.Pipeline.ID))
	if project == "" {
		s.logger.Debug("the project namer answered no name for runtime status")
		return stamp(RuntimeStatus{State: StateUnknown})
	}
	output, err := process.RunCompose(ctx, process.DockerComposePs, project, document.Dir)
	var present, determined bool
	if err != nil {
		reason := s.psFailureReason(ctx, err)
		if reason != "" {
			s.logger.Debug("runtime status could not reach docker for compose ps", "kind", string(process.KindOf(err)), "reason", string(reason))
			return stamp(RuntimeStatus{State: StateUnknown, Reason: reason})
		}
		// Docker is reachable but ps still failed. Real compose cannot
		// read generated/compose.yaml when no deploy ever wrote it (the
		// never-deployed location), and exits before listing anything:
		// that absence is "no containers", falling through to the record
		// and file precedence. Any other failure is an unknown without a
		// reason, never coerced into stopped or neverDeployed.
		present, determined = composeGenerated(dir)
		if !determined || present {
			s.logger.Debug("runtime status could not read compose ps", "kind", string(process.KindOf(err)))
			return stamp(RuntimeStatus{State: StateUnknown})
		}
		s.logger.Debug("runtime status saw compose ps fail because no compose file exists yet", "kind", string(process.KindOf(err)))
	} else {
		containers, parseErr := parsePsOutput(output.Stdout)
		if parseErr != nil {
			s.logger.Debug("runtime status could not parse compose ps output")
			return stamp(RuntimeStatus{State: StateUnknown})
		}
		if len(containers) > 0 {
			return stamp(runtimeFromContainers(containers))
		}
		present, determined = composeGenerated(dir)
	}
	if s.hasOperationRecord(location) {
		return stamp(RuntimeStatus{State: StateStopped})
	}
	if !determined {
		return stamp(RuntimeStatus{State: StateUnknown})
	}
	if present {
		return stamp(RuntimeStatus{State: StateStopped})
	}
	return stamp(RuntimeStatus{State: StateNeverDeployed})
}

func (s *Store) hasOperationRecord(location catalog.Location) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[location]
	return ok && record.hasOperation
}

// psFailureReason maps a failed compose ps to why Docker could not be
// reached, or empty when Docker is reachable and the failure is something
// else (unknown without a reason). Recognized stderr (daemon unreachable,
// permission denied), notFound, timedOut and unsupported map directly;
// anything else prereq actually determined as unavailable is mapped, and a
// Docker that prereq calls available leaves no reason.
func (s *Store) psFailureReason(ctx context.Context, err error) StatusReason {
	kind := prereq.DockerFailure(err)
	if kind == prereq.KindFailed {
		report := prereq.Check(ctx)
		entry, ok := report.Entry(prereq.Docker)
		if !ok || entry.Kind == prereq.KindAvailable {
			return ""
		}
		kind = entry.Kind
	}
	return statusReasonFor(kind)
}

func statusReasonFor(kind prereq.Kind) StatusReason {
	switch kind {
	case prereq.KindNotInstalled:
		return ReasonNotInstalled
	case prereq.KindDaemonUnreachable:
		return ReasonDaemonUnreachable
	case prereq.KindPermissionDenied:
		return ReasonPermissionDenied
	case prereq.KindTimedOut:
		return ReasonTimedOut
	case prereq.KindUnsupported:
		return ReasonUnsupported
	case prereq.KindFailed:
		return ReasonFailed
	default:
		return ""
	}
}

// composeGenerated answers whether generated/compose.yaml is present in
// the pipeline directory, through the guard-rooted path, and whether that
// could be determined at all. Only a missing file is determined absent; a
// guard refusal or other stat error is undetermined (unknown, no reason).
func composeGenerated(dir projectfs.Path) (present, determined bool) {
	generated, err := dir.Join("generated")
	if err != nil {
		return false, false
	}
	compose, err := generated.Join("compose.yaml")
	if err != nil {
		return false, false
	}
	info, err := compose.Lstat()
	if err != nil {
		if projectfs.KindOf(err) == projectfs.KindNotFound {
			return false, true
		}
		return false, false
	}
	if !info.Mode().IsRegular() {
		return false, false
	}
	return true, true
}

// psContainer is the subset of one docker compose ps -a --format json
// object the derivation reads. Compose emits State as the container's
// status word and ExitCode as an integer; OOMKilled is not part of
// compose ps output but is accepted where a fixture or a future Compose
// supplies it (deploy/CLAUDE.md states the limit).
type psContainer struct {
	State     string `json:"State"`
	ExitCode  *int   `json:"ExitCode"`
	OOMKilled bool   `json:"OOMKilled"`
}

// parsePsOutput reads compose ps JSON: one object per line as Compose
// emits it, or a JSON array. Empty output is no containers.
func parsePsOutput(stdout []byte) ([]psContainer, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	if trimmed[0] == '[' {
		var list []psContainer
		if err := decoder.Decode(&list); err != nil {
			return nil, err
		}
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			return nil, errors.New("trailing data after compose ps array")
		}
		return list, nil
	}
	var list []psContainer
	for {
		var container psContainer
		err := decoder.Decode(&container)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		list = append(list, container)
	}
	return list, nil
}

// runtimeFromContainers maps the project's containers to one state. One
// container is the normal case; several that agree keep that state and
// several that disagree are unknown, never a guess from one of them.
func runtimeFromContainers(containers []psContainer) RuntimeStatus {
	first := runtimeFromContainer(containers[0])
	for _, container := range containers[1:] {
		next := runtimeFromContainer(container)
		if !sameRuntime(first, next) {
			return RuntimeStatus{State: StateUnknown}
		}
	}
	return first
}

// runtimeFromContainer is the state table for one container: running,
// restarting, exited zero as stopped with exitCode 0, exited non-zero or
// OOMKilled as failed with its exitCode, and every other state (created,
// paused, removing, dead, an unseen word) unknown without a reason.
func runtimeFromContainer(container psContainer) RuntimeStatus {
	if container.OOMKilled {
		if container.ExitCode == nil {
			return RuntimeStatus{State: StateUnknown}
		}
		code := *container.ExitCode
		return RuntimeStatus{State: StateFailed, ExitCode: &code}
	}
	switch container.State {
	case "running":
		return RuntimeStatus{State: StateRunning}
	case "restarting":
		return RuntimeStatus{State: StateRestarting}
	case "exited":
		if container.ExitCode == nil {
			return RuntimeStatus{State: StateUnknown}
		}
		code := *container.ExitCode
		if code == 0 {
			return RuntimeStatus{State: StateStopped, ExitCode: &code}
		}
		return RuntimeStatus{State: StateFailed, ExitCode: &code}
	default:
		return RuntimeStatus{State: StateUnknown}
	}
}
