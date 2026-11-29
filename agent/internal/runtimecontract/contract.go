// Package runtimecontract is the contract the generated Python, TypeScript
// and Go runtimes (#17, #18, #19), their images (#20) and the deploy-time
// environment mapping (#68) share (#89). The rules are prose in CLAUDE.md,
// each held by a case in testdata/cases.json; this file holds only what code
// on the agent side has to spell: the environment variable table, the exit
// codes, the default consumer group and the dead-letter headers. A variable
// name is spelled here and nowhere else.
//
// It imports nothing from the agent and only the standard library
// (source_test.go), so every package may use it.
package runtimecontract

// Side is one of the two Kafka connections a runtime has. There is no third:
// a validate step's dead-letter topic is produced to through Destination.
type Side string

// The two sides, as they appear in a variable name.
const (
	Source      Side = "SOURCE"
	Destination Side = "DESTINATION"
)

// ReservedPrefix starts every name in the table. A pipeline whose
// runtimeConfiguration.environmentVariableNames lists a name with it is a
// finding for #36, never something a runtime resolves.
const ReservedPrefix = "KPV_"

// The table: eight variables per side. Each value format is in CLAUDE.md
// under "The environment variable table".
const (
	SourceBootstrapServers     = "KPV_SOURCE_BOOTSTRAP_SERVERS"
	SourceSecurityProtocol     = "KPV_SOURCE_SECURITY_PROTOCOL"
	SourceSASLMechanism        = "KPV_SOURCE_SASL_MECHANISM"
	SourceSASLUsername         = "KPV_SOURCE_SASL_USERNAME"
	SourceSASLPassword         = "KPV_SOURCE_SASL_PASSWORD"
	SourceTLSCACertificate     = "KPV_SOURCE_TLS_CA_CERTIFICATE"
	SourceTLSClientCertificate = "KPV_SOURCE_TLS_CLIENT_CERTIFICATE"
	SourceTLSClientKey         = "KPV_SOURCE_TLS_CLIENT_KEY"

	DestinationBootstrapServers     = "KPV_DESTINATION_BOOTSTRAP_SERVERS"
	DestinationSecurityProtocol     = "KPV_DESTINATION_SECURITY_PROTOCOL"
	DestinationSASLMechanism        = "KPV_DESTINATION_SASL_MECHANISM"
	DestinationSASLUsername         = "KPV_DESTINATION_SASL_USERNAME"
	DestinationSASLPassword         = "KPV_DESTINATION_SASL_PASSWORD"
	DestinationTLSCACertificate     = "KPV_DESTINATION_TLS_CA_CERTIFICATE"
	DestinationTLSClientCertificate = "KPV_DESTINATION_TLS_CLIENT_CERTIFICATE"
	DestinationTLSClientKey         = "KPV_DESTINATION_TLS_CLIENT_KEY"
)

// Names answers every variable name of a side in table order, which is the
// order a runtime checks them in. It answers nil for any other side.
func Names(side Side) []string {
	switch side {
	case Source:
		return []string{
			SourceBootstrapServers, SourceSecurityProtocol,
			SourceSASLMechanism, SourceSASLUsername, SourceSASLPassword,
			SourceTLSCACertificate, SourceTLSClientCertificate, SourceTLSClientKey,
		}
	case Destination:
		return []string{
			DestinationBootstrapServers, DestinationSecurityProtocol,
			DestinationSASLMechanism, DestinationSASLUsername, DestinationSASLPassword,
			DestinationTLSCACertificate, DestinationTLSClientCertificate, DestinationTLSClientKey,
		}
	}
	return nil
}

// Exit codes: one table for all three runtimes. A crash outside the contract
// (an uncaught interpreter error, a Go panic in the runtime itself) exits with
// whatever the language gives, which is none of these but ExitStopped.
const (
	ExitStopped       = 0  // a clean stop: SIGTERM or SIGINT
	ExitKafkaFailure  = 69 // the Kafka client failed: a refused produce, a failed connect, consume or commit
	ExitStepFailure   = 70 // a step, or the source payload, failed one message
	ExitConfiguration = 78 // a variable or the user's code could not be used; nothing was consumed
)

// DefaultConsumerGroup is the group a source with no consumerGroupId joins:
// the one per pipeline the schema says the agent generates, which #32 uses
// too. A given consumerGroupId is used as written instead.
func DefaultConsumerGroup(pipelineID string) string {
	return "kpv-" + pipelineID
}

// The headers a dead letter carries after the message's own.
const (
	DeadLetterStepHeader  = "kpv-dead-letter-step"  // the validate step's id
	DeadLetterFieldHeader = "kpv-dead-letter-field" // the field of the first rule that failed
)

// LowestPython is the lowest Python the Python runtime supports, and the
// version #20's Python image is tagged with. Node's is the major of .nvmrc and
// Go's the go directive of agent/go.mod; neither is repeated here.
const LowestPython = "3.10"
