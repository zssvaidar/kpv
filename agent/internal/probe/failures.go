package probe

// FailureKind is why a connectivity check did not reach a usable broker, as
// connection.schema.json $defs/probeFailureKind fixes it. The script answers
// one of these codes; this package only maps a code to the kind and to the
// fixed sentence below.
type FailureKind string

// Every failure kind, in the schema's order.
const (
	FailureDNS                FailureKind = "dns"
	FailureTimeout            FailureKind = "timeout"
	FailureTLS                FailureKind = "tls"
	FailureAuth               FailureKind = "auth"
	FailureAdvertisedListener FailureKind = "advertisedListener"
	FailureTopicMissing       FailureKind = "topicMissing"
	FailureConnectionValues   FailureKind = "connectionValues"
)

// sentences is the one fixed sentence each kind is said in. No value a user
// or broker supplied is ever put into one.
var sentences = map[FailureKind]string{
	FailureDNS:                "A bootstrap host name could not be resolved. Check the connection's bootstrap servers.",
	FailureTimeout:            "No broker answered within the check's time limit. Check that the broker is running and reachable from Docker.",
	FailureTLS:                "The TLS handshake with the broker failed. Check the CA certificate and the broker's certificate.",
	FailureAuth:               "The broker rejected the connection's SASL credentials. Check the mechanism, username and password.",
	FailureAdvertisedListener: "A broker was reached, but the listener it advertises could not be reached. Check the broker's advertised listeners and Docker's network.",
	FailureTopicMissing:       "The broker answered, but it has no topic with that name. Check the topic name.",
	FailureConnectionValues:   "The stored connection could not be used as it is written. Check its values in the connections screen.",
}

// failure builds the fixed failure of one kind.
func failure(kind FailureKind) *Failure {
	return &Failure{Kind: kind, Message: sentences[kind]}
}
