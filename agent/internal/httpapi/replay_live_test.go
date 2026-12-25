// A replay beside a real broker (#29): the pipeline's own consumer group has
// a committed offset, a replay runs the pipeline's custom code, and neither
// the group's offset nor either topic's end has moved. Gated on
// KPV_TEST_DOCKER and KPV_TEST_KAFKA, against the docker broker in
// internal/sample/CLAUDE.md.

package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

func TestLiveReplayLeavesThePipelinesGroupAndTopicsAlone(t *testing.T) {
	if os.Getenv("KPV_TEST_DOCKER") == "" || os.Getenv("KPV_TEST_KAFKA") == "" {
		t.Skip("the live replay test needs KPV_TEST_DOCKER=1 and KPV_TEST_KAFKA=<host:port> set (the docker broker in internal/sample/CLAUDE.md)")
	}
	broker := os.Getenv("KPV_TEST_KAFKA")
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			language.need(t)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			var raw [6]byte
			_, _ = rand.Read(raw[:])
			id := "replay-live-" + hex.EncodeToString(raw[:])
			in, out, group := id+".in", id+".out", runtimecontract.DefaultConsumerGroup(id)

			kafka, err := kgo.NewClient(kgo.SeedBrokers(broker))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(kafka.Close)
			create := kmsg.NewPtrCreateTopicsRequest()
			create.TimeoutMillis = 10000
			for _, topic := range []string{in, out} {
				create.Topics = append(create.Topics, kmsg.CreateTopicsRequestTopic{Topic: topic, NumPartitions: 1, ReplicationFactor: 1})
			}
			created, err := create.RequestWith(ctx, kafka)
			if err != nil {
				t.Fatalf("create the topics: %v", err)
			}
			for _, topic := range created.Topics {
				if topic.ErrorCode != 0 {
					t.Fatalf("create %s answered error code %d", topic.Topic, topic.ErrorCode)
				}
			}
			for _, value := range []string{`{"n":1}`, `{"n":2}`, `{"n":3}`} {
				if err := kafka.ProduceSync(ctx, &kgo.Record{Topic: in, Value: []byte(value)}).FirstErr(); err != nil {
					t.Fatalf("produce: %v", err)
				}
			}

			// The deployed pipeline's place: a member of its group that has
			// committed the first record and stays in the group.
			deployed, err := kgo.NewClient(kgo.SeedBrokers(broker), kgo.ConsumerGroup(group),
				kgo.ConsumeTopics(in), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(deployed.Close)
			var records []*kgo.Record
			for len(records) < 3 {
				fetches := deployed.PollFetches(ctx)
				if err := fetches.Err(); err != nil {
					t.Fatalf("poll: %v", err)
				}
				records = append(records, fetches.Records()...)
			}
			if err := deployed.CommitRecords(ctx, records[0]); err != nil {
				t.Fatalf("commit: %v", err)
			}
			before := brokerPlace{committedIn(ctx, t, kafka, group, in), endOf(ctx, t, kafka, in), endOf(ctx, t, kafka, out)}
			if want := (brokerPlace{1, 3, 0}); before != want {
				t.Fatalf("before the replay the broker stands at %+v, want %+v", before, want)
			}

			tree := newReplayTree(t, replay.Options{RunCode: true})
			tree.writeCode(t, language, "json", 0, codeText{
				"def Enrich(message):\n    message.value[\"n\"] += 10\n    return message\n",
				"export function Enrich(message: any) {\n  message.value.n += 10;\n  return message;\n}\n",
			})
			document := codePipeline(language.name, "json", codeStep{"enrich", "src/enrich." + language.extension, 0})
			tree.writePipeline(t, "orders", strings.NewReplacer("id: orders\n", "id: "+id+"\n", "orders.in", in, "orders.out", out).Replace(document))
			result := tree.runCode(t, `{"n":1}`, `{"n":2}`, `{"n":3}`)
			for index, want := range []string{`{"n":11}`, `{"n":12}`, `{"n":13}`} {
				cameOut(t, result.Messages[index], want)
			}

			after := brokerPlace{committedIn(ctx, t, kafka, group, in), endOf(ctx, t, kafka, in), endOf(ctx, t, kafka, out)}
			if after != before {
				t.Errorf("the replay moved the broker from %+v to %+v", before, after)
			}
			// Control: the same reading sees a commit, so it would have
			// seen the replay make one.
			if err := deployed.CommitRecords(ctx, records[2]); err != nil {
				t.Fatalf("commit: %v", err)
			}
			if got := committedIn(ctx, t, kafka, group, in); got != 3 {
				t.Errorf("after a commit the group stands at %d, want 3", got)
			}
		})
	}
}

// brokerPlace is where a pipeline stands on the broker: its group's
// committed offset, and the end of its source and destination topics.
type brokerPlace struct{ committed, sourceEnd, destinationEnd int64 }

func committedIn(ctx context.Context, t *testing.T, kafka *kgo.Client, group, topic string) int64 {
	t.Helper()
	request := kmsg.NewPtrOffsetFetchRequest()
	request.Group = group
	request.Topics = []kmsg.OffsetFetchRequestTopic{{Topic: topic, Partitions: []int32{0}}}
	response, err := request.RequestWith(ctx, kafka)
	if err != nil {
		t.Fatalf("read the group's offset: %v", err)
	}
	if response.ErrorCode != 0 || len(response.Topics) != 1 || len(response.Topics[0].Partitions) != 1 || response.Topics[0].Partitions[0].ErrorCode != 0 {
		t.Fatalf("the group's offset answered %+v", response)
	}
	return response.Topics[0].Partitions[0].Offset
}

func endOf(ctx context.Context, t *testing.T, kafka *kgo.Client, topic string) int64 {
	t.Helper()
	partition := kmsg.NewListOffsetsRequestTopicPartition()
	partition.Timestamp = -1
	request := kmsg.NewPtrListOffsetsRequest()
	request.ReplicaID = -1
	request.Topics = []kmsg.ListOffsetsRequestTopic{{Topic: topic, Partitions: []kmsg.ListOffsetsRequestTopicPartition{partition}}}
	response, err := request.RequestWith(ctx, kafka)
	if err != nil {
		t.Fatalf("read the end of %s: %v", topic, err)
	}
	if len(response.Topics) != 1 || len(response.Topics[0].Partitions) != 1 || response.Topics[0].Partitions[0].ErrorCode != 0 {
		t.Fatalf("the end of %s answered %+v", topic, response)
	}
	return response.Topics[0].Partitions[0].Offset
}
