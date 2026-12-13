package sample

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"time"

	"github.com/twmb/franz-go/pkg/kerr"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"
	"github.com/twmb/franz-go/pkg/sasl"
	"github.com/twmb/franz-go/pkg/sasl/plain"
	"github.com/twmb/franz-go/pkg/sasl/scram"

	"github.com/zssvaidar/kpv/agent/internal/connections"
)

// franzFactory is the live client: franz-go v1.22.3, the version #89 pins
// for the generated Go runtime, as a direct agent dependency. Parity for
// those runtimes' settings mapping is therefore exact; for Python and
// TypeScript pipelines the wire behaviour (SASL, TLS, metadata) is the same
// protocol under a different client stack, which sample/CLAUDE.md states as
// a limit.
//
// The pinned API consumes directly, with no consumer group at all:
// AddConsumePartitions at each partition's end offset, which creates no
// group on the broker, commits nothing and cannot disturb a pipeline's
// group. No ephemeral-group fallback is needed (sample/CLAUDE.md).
func franzFactory(connection connections.Connection) (client, error) {
	options, err := clientOptions(connection)
	if err != nil {
		return nil, err
	}
	kafka, err := kgo.NewClient(options...)
	if err != nil {
		return nil, &Error{Kind: KindIO}
	}
	return &franzClient{client: kafka}, nil
}

// clientOptions maps a stored connection record onto franz-go client options,
// per #89's Go column for every securityProtocol and saslMechanism the
// connection schema allows. Resolved credential values exist only inside the
// options handed to the client, built by tlsConfigFor and saslFor below:
// never in an error (the kinds only), never in a log, and those two are the
// only functions in the package that call Reveal (source_test.go).
func clientOptions(connection connections.Connection) ([]kgo.Opt, error) {
	options := []kgo.Opt{
		kgo.SeedBrokers(connection.BootstrapServers...),
		kgo.ClientID(sampleClientID),
		kgo.FetchMaxBytes(fetchMaxBytes),
		kgo.FetchMaxPartitionBytes(fetchMaxPartitionBytes),
	}
	protocol := connection.SecurityProtocol
	if protocol == "SSL" || protocol == "SASL_SSL" {
		config, err := tlsConfigFor(connection)
		if err != nil {
			return nil, err
		}
		options = append(options, kgo.DialTLSConfig(config))
	}
	if protocol == "SASL_PLAINTEXT" || protocol == "SASL_SSL" {
		mechanism, err := saslFor(connection)
		if err != nil {
			return nil, err
		}
		options = append(options, kgo.SASL(mechanism))
	}
	return options, nil
}

// tlsConfigFor is the TLS half of the mapping: a CA pool from the record's
// PEM text when it carries one (the system pool otherwise), and the client
// certificate pair when the record carries both halves. It is the one place
// the client key's value is revealed, into tls.X509KeyPair and nowhere else.
func tlsConfigFor(connection connections.Connection) (*tls.Config, error) {
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	if connection.TLSCACertificate != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(connection.TLSCACertificate)) {
			return nil, &Error{Kind: KindTLS}
		}
		config.RootCAs = pool
	}
	if connection.TLSClientCertificate != "" || connection.TLSClientKey != nil {
		if connection.TLSClientCertificate == "" || connection.TLSClientKey == nil {
			return nil, &Error{Kind: KindTLS}
		}
		pair, err := tls.X509KeyPair(
			[]byte(connection.TLSClientCertificate),
			[]byte(connection.TLSClientKey.Reveal()),
		)
		if err != nil {
			return nil, &Error{Kind: KindTLS}
		}
		config.Certificates = []tls.Certificate{pair}
	}
	return config, nil
}

// saslFor is the SASL half of the mapping, for every mechanism the schema
// allows. It is the one place the password's value is revealed, into the
// mechanism's credentials and nowhere else.
func saslFor(connection connections.Connection) (sasl.Mechanism, error) {
	password := ""
	if connection.SASLPassword != nil {
		password = connection.SASLPassword.Reveal()
	}
	switch connection.SASLMechanism {
	case "PLAIN":
		return plain.Auth{User: connection.SASLUsername, Pass: password}.AsMechanism(), nil
	case "SCRAM-SHA-256":
		return scram.Auth{User: connection.SASLUsername, Pass: password}.AsSha256Mechanism(), nil
	case "SCRAM-SHA-512":
		return scram.Auth{User: connection.SASLUsername, Pass: password}.AsSha512Mechanism(), nil
	default:
		return nil, &Error{Kind: KindIO}
	}
}

type franzClient struct {
	client *kgo.Client
}

func (f *franzClient) close() { f.client.Close() }

// partitions is the metadata-first lookup: it asks for this topic alone,
// with auto-creation off, so a topic that does not exist answers
// topicMissing rather than being created empty and answering idle. An
// unseen topic is re-asked for metadataTopicGrace (see sample.go) before it
// is declared missing.
func (f *franzClient) partitions(ctx context.Context, topic string) ([]int32, error) {
	grace, cancel := context.WithTimeout(ctx, metadataTopicGrace)
	defer cancel()
	for {
		partitions, missing, err := f.partitionsOnce(ctx, topic)
		if err != nil {
			return nil, err
		}
		if !missing {
			return partitions, nil
		}
		if grace.Err() != nil {
			return nil, errTopicMissing
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-grace.Done():
			timer.Stop()
			return nil, errTopicMissing
		case <-timer.C:
		}
	}
}

func (f *franzClient) partitionsOnce(ctx context.Context, topic string) (partitions []int32, missing bool, err error) {
	request := kmsg.NewPtrMetadataRequest()
	request.Topics = []kmsg.MetadataRequestTopic{{Topic: &topic}}
	request.AllowAutoTopicCreation = false
	response, err := f.client.Request(ctx, request)
	if err != nil {
		return nil, false, err
	}
	metadata, ok := response.(*kmsg.MetadataResponse)
	if !ok {
		return nil, false, &Error{Kind: KindIO}
	}
	for _, found := range metadata.Topics {
		if found.Topic == nil || *found.Topic != topic {
			continue
		}
		if found.ErrorCode != 0 {
			if found.ErrorCode == kerr.UnknownTopicOrPartition.Code {
				return nil, true, nil
			}
			return nil, false, &Error{Kind: KindIO}
		}
		partitions := make([]int32, 0, len(found.Partitions))
		for _, partition := range found.Partitions {
			partitions = append(partitions, partition.Partition)
		}
		return partitions, false, nil
	}
	return nil, true, nil
}

// start begins direct consumption at each partition's latest end: the
// offset the broker reports when the first fetch resolves AtEnd, which for
// a sample is the end as of the fetch, moments after the metadata above.
func (f *franzClient) start(topic string, partitions []int32) {
	offsets := make(map[int32]kgo.Offset, len(partitions))
	for _, partition := range partitions {
		offsets[partition] = kgo.NewOffset().AtEnd()
	}
	f.client.AddConsumePartitions(map[string]map[int32]kgo.Offset{topic: offsets})
}

// poll is one fetch. The context is the poll's own: cancelling it ends the
// poll with the context's error, which the consume loop reads as shutdown.
func (f *franzClient) poll(ctx context.Context) ([]Record, error) {
	fetches := f.client.PollFetches(ctx)
	if err := fetches.Err(); err != nil {
		return nil, err
	}
	records := fetches.Records()
	out := make([]Record, 0, len(records))
	for _, record := range records {
		headers := make([]Header, 0, len(record.Headers))
		for _, header := range record.Headers {
			headers = append(headers, Header{Name: header.Key, Value: header.Value})
		}
		out = append(out, Record{
			Key:       record.Key,
			Value:     record.Value,
			Headers:   headers,
			Timestamp: record.Timestamp,
			Partition: record.Partition,
			Offset:    record.Offset,
		})
	}
	return out, nil
}
