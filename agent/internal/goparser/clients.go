package goparser

import "strings"

// The one covered client: franz-go, whose module path is the go.mod row of
// internal/manifests' client table (#22) and whose version the #19 runtime
// pins. Only the kgo package is read; the module's other packages (pkg/kadm,
// pkg/sasl/...) are neither covered nor named unsupported.
const (
	// CoveredModule is franz-go's module path, the manifests table's name.
	coveredModule = "github.com/twmb/franz-go"
	// coveredPackage is the package whose Client this parser recognizes.
	coveredPackage = coveredModule + "/pkg/kgo"
	// coveredName is what a warning calls it.
	coveredName = "franz-go"
	// defaultPackageName is coveredPackage's name when the import has no
	// alias.
	defaultPackageName = "kgo"
)

// client is one Go Kafka client this parser does not cover: its name, for a
// warning, and the module paths an import of it starts with.
type client struct {
	name    string
	modules []string
}

// unsupportedClients are the other common Go Kafka clients, named in
// CLAUDE.md. A file importing one of them is answered unrecognized with a
// warning naming it, so a person is told why nothing was recognized rather
// than left guessing. Widening the covered set is #22's and #19's to settle,
// not this parser's.
var unsupportedClients = []client{
	{name: "confluent-kafka-go", modules: []string{"github.com/confluentinc/confluent-kafka-go"}},
	{name: "sarama", modules: []string{"github.com/IBM/sarama", "github.com/Shopify/sarama"}},
	{name: "kafka-go", modules: []string{"github.com/segmentio/kafka-go"}},
	{name: "goka", modules: []string{"github.com/lovoo/goka"}},
	{name: "sangrenel", modules: []string{"github.com/jamiealquiza/sangrenel"}},
}

// unsupportedClient answers the client an import path belongs to, matching a
// module path exactly or as a prefix of a package inside it.
func unsupportedClient(path string) (client, bool) {
	for _, candidate := range unsupportedClients {
		for _, module := range candidate.modules {
			if path == module || strings.HasPrefix(path, module+"/") {
				return candidate, true
			}
		}
	}
	return client{}, false
}
