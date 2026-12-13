package connectionenv

import "github.com/zssvaidar/kpv/agent/internal/runtimecontract"

// sideNames is one side's eight variable names, each taken from #89's table
// (internal/runtimecontract). No name is spelled in this package: every
// field below is one of that package's constants, and all() answers them in
// the table's order, which TestTheNamesAreTheContractsTableInItsOrder holds
// against runtimecontract.Names.
type sideNames struct {
	bootstrapServers     string
	securityProtocol     string
	saslMechanism        string
	saslUsername         string
	saslPassword         string
	tlsCACertificate     string
	tlsClientCertificate string
	tlsClientKey         string
}

func (n sideNames) all() []string {
	return []string{
		n.bootstrapServers, n.securityProtocol,
		n.saslMechanism, n.saslUsername, n.saslPassword,
		n.tlsCACertificate, n.tlsClientCertificate, n.tlsClientKey,
	}
}

// namesOf answers the names of side, and false for any other side.
func namesOf(side runtimecontract.Side) (sideNames, bool) {
	switch side {
	case runtimecontract.Source:
		return sideNames{
			bootstrapServers:     runtimecontract.SourceBootstrapServers,
			securityProtocol:     runtimecontract.SourceSecurityProtocol,
			saslMechanism:        runtimecontract.SourceSASLMechanism,
			saslUsername:         runtimecontract.SourceSASLUsername,
			saslPassword:         runtimecontract.SourceSASLPassword,
			tlsCACertificate:     runtimecontract.SourceTLSCACertificate,
			tlsClientCertificate: runtimecontract.SourceTLSClientCertificate,
			tlsClientKey:         runtimecontract.SourceTLSClientKey,
		}, true
	case runtimecontract.Destination:
		return sideNames{
			bootstrapServers:     runtimecontract.DestinationBootstrapServers,
			securityProtocol:     runtimecontract.DestinationSecurityProtocol,
			saslMechanism:        runtimecontract.DestinationSASLMechanism,
			saslUsername:         runtimecontract.DestinationSASLUsername,
			saslPassword:         runtimecontract.DestinationSASLPassword,
			tlsCACertificate:     runtimecontract.DestinationTLSCACertificate,
			tlsClientCertificate: runtimecontract.DestinationTLSClientCertificate,
			tlsClientKey:         runtimecontract.DestinationTLSClientKey,
		}, true
	}
	return sideNames{}, false
}

// Reserved answers every variable name of side, in table order: what this
// mapping writes for it, and what a user line or a pipeline's
// runtimeConfiguration.environmentVariableNames may not take. It is
// runtimecontract.Names(side).
func Reserved(side runtimecontract.Side) []string {
	names, ok := namesOf(side)
	if !ok {
		return nil
	}
	return names.all()
}
