package manifests

// Client is one recognized Kafka client: its name in the one manifest kind
// it is matched in.
type Client struct {
	Kind Kind
	Name string
}

// clients is the table of recognized Kafka clients, written out in
// CLAUDE.md. It starts from #89's runtime clients; #38, #39 and #40 add the
// clients their patterns cover.
var clients = []Client{
	{Kind: Requirements, Name: "confluent-kafka"},
	{Kind: PackageJSON, Name: "@confluentinc/kafka-javascript"},
	{Kind: GoMod, Name: "github.com/twmb/franz-go"},
}

// Clients is a copy of the table, in its order.
func Clients() []Client { return append([]Client(nil), clients...) }

// recognized is the table names of the clients among dependencies, matched
// within kind only: a requirements.txt name after PEP 503 normalization
// (dependencies already are), a package.json name or go.mod module path
// exactly.
func recognized(kind Kind, dependencies []Dependency) []string {
	var out []string
	seen := map[string]bool{}
	for _, dependency := range dependencies {
		for _, client := range clients {
			want := client.Name
			if kind == Requirements {
				want = normalizePython(want)
			}
			if client.Kind == kind && dependency.Name == want && !seen[client.Name] {
				seen[client.Name] = true
				out = append(out, client.Name)
			}
		}
	}
	return out
}
