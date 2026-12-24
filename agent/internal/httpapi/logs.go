package httpapi

import (
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/channel"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
)

// The log snapshot query (#34, slice 1): GET /api/pipelines/logs?root=&directory=
// answers the pipeline's current or last container log follower from the
// deploy service's in-memory ring. The channel has no replay, so this is how
// a late viewer reconciles: subscribe first, then snapshot, deduplicating by
// (generation, seq). Location failures are the same deploy error kinds the
// status query answers. Registered beside the deploy routes in newHandler.
const logsPattern = "GET /api/pipelines/logs"

// deployLogsRoute answers GET /api/pipelines/logs.
func (g *guard) deployLogsRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.deploy == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writeDeployError(w, &deploy.Error{Kind: deploy.KindInvalid})
			return
		}
		snapshot, err := g.deploy.Logs(location)
		if err != nil {
			g.logger.Debug("a logs snapshot was not answered", "kind", string(deploy.KindOf(err)))
			writeDeployError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, deployLogsOf(snapshot))
	}
}

// deployLogsOf turns the service's snapshot into the wire shape: lines is
// always present (empty marshals as []), generation and firstSeq ride only
// when present, and ended rides exactly when a generation exists and is no
// longer following.
func deployLogsOf(snapshot *deploy.LogsSnapshot) DeployLogs {
	out := DeployLogs{
		Following:     snapshot.Following,
		LastSeq:       int(snapshot.LastSeq),
		DroppedBefore: int(snapshot.DroppedBefore),
		Lines:         make([]LogLine, 0, len(snapshot.Lines)),
	}
	if snapshot.Generation != "" {
		generation := snapshot.Generation
		out.Generation = &generation
	}
	if snapshot.Ended != "" && !snapshot.Following {
		ended := LogEndedReason(snapshot.Ended)
		out.Ended = &ended
	}
	if len(snapshot.Lines) > 0 {
		firstSeq := int(snapshot.Lines[0].Seq)
		out.FirstSeq = &firstSeq
	}
	for _, line := range snapshot.Lines {
		out.Lines = append(out.Lines, LogLine{
			Seq:    int(line.Seq),
			Stream: LogStream(line.Stream),
			Text:   line.Text,
		})
	}
	return out
}

// PublishLog backs deploy's LogPublisher seam with the channel hub (#34,
// slice 1): a lines event carries {event, generation, lines} with no
// top-level seq and no token, and an ended event carries {event,
// generation, seq, reason} where seq is the generation's last seq.
func (p deployPublisher) PublishLog(pipelineID string, event deploy.LogEvent) {
	payload := channel.ChannelPayload{
		"event":      event.Event,
		"generation": event.Generation,
	}
	switch event.Event {
	case "lines":
		lines := make([]LogLine, 0, len(event.Lines))
		for _, line := range event.Lines {
			lines = append(lines, LogLine{
				Seq:    int(line.Seq),
				Stream: LogStream(line.Stream),
				Text:   line.Text,
			})
		}
		payload["lines"] = lines
	case "ended":
		payload["seq"] = event.Seq
		payload["reason"] = event.Reason
	}
	p.hub.Publish(channel.ChannelMessage{
		Kind:       channel.ChannelMessageKindLog,
		PipelineID: channel.PipelineID(pipelineID),
		Payload:    payload,
	})
}
