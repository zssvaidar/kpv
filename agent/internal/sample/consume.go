package sample

import (
	"context"
	"time"
)

// client is the slice of a Kafka client a sample needs, behind an interface
// so the bounds and outcome logic run against a fake in a test and against
// franz-go live. partitions is the metadata-first lookup that tells a
// missing topic from an unreachable broker; poll delivers the next batch,
// blocking until the context ends it.
type client interface {
	partitions(ctx context.Context, topic string) ([]int32, error)
	start(topic string, partitions []int32)
	poll(ctx context.Context) ([]Record, error)
	close()
}

type pollResult struct {
	records []Record
	err     error
}

// consume waits for count live records from the partitions' latest end. One
// goroutine polls because a poll must be interruptible by either timer: the
// idle window, reset by every record that arrives, and the overall deadline
// taken at the sample's start. Reaching the count, the idle window and the
// deadline each answer the messages collected so far with their outcome; a
// stream failure answers an *Error and no partial result, because none of
// the three outcomes describes it.
func (s *Sampler) consume(ctx, deadlineCtx context.Context, kafka client, request Request, count int) (Result, error) {
	pollCtx, cancelPoll := context.WithCancel(deadlineCtx)
	defer cancelPoll()

	results := make(chan pollResult, 1)
	go func() {
		for {
			records, err := kafka.poll(pollCtx)
			if err != nil {
				results <- pollResult{err: err}
				return
			}
			if len(records) == 0 {
				continue
			}
			select {
			case results <- pollResult{records: records}:
			case <-pollCtx.Done():
				return
			}
		}
	}()

	messages := make([]Message, 0, count)
	idle := time.NewTimer(s.options.IdleWindow)
	defer idle.Stop()
	resetIdle := func() {
		if !idle.Stop() {
			select {
			case <-idle.C:
			default:
			}
		}
		idle.Reset(s.options.IdleWindow)
	}

	for {
		select {
		case <-ctx.Done():
			return Result{}, s.refuse(request.Name, &Error{Kind: KindTimeout})
		case <-deadlineCtx.Done():
			if ctx.Err() != nil {
				return Result{}, s.refuse(request.Name, &Error{Kind: KindTimeout})
			}
			return Result{Messages: messages, Outcome: OutcomeTimeout}, nil
		case <-idle.C:
			return Result{Messages: messages, Outcome: OutcomeIdle}, nil
		case batch := <-results:
			if batch.err != nil {
				if pollCtx.Err() != nil {
					// The poll was ended by one of the timers above or by
					// the caller's cancellation, and the select is about
					// to say which; a stream error racing shutdown is not
					// a fourth outcome.
					continue
				}
				return Result{}, s.refuse(request.Name, &Error{Kind: classify(batch.err)})
			}
			for _, record := range batch.records {
				messages = append(messages, MapRecord(record, s.options.MaxPayloadBytes))
				if len(messages) >= count {
					return Result{Messages: messages, Outcome: OutcomeCount}, nil
				}
			}
			resetIdle()
		}
	}
}
