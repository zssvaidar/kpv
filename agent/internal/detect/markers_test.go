package detect

import (
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/manifests"
)

// Every client in manifests' table has a marker for its own manifest kind's
// language, and every marker is a client's: adding a client (#38-#40) without
// a marker fails here.
func TestEveryRecognizedClientHasAMarkerAndEveryMarkerAClient(t *testing.T) {
	t.Parallel()
	clients := manifests.Clients()
	if len(clients) == 0 {
		t.Fatal("manifests.Clients() is empty, so this test is looking at the wrong thing")
	}
	named := map[string]bool{}
	for _, client := range clients {
		named[client.Name] = true
		marker, ok := markers[client.Name]
		if !ok {
			t.Errorf("client %s (%s) has no import marker", client.Name, client.Kind)
			continue
		}
		if want := manifestLanguages[client.Kind]; marker.language != want {
			t.Errorf("client %s is a %s manifest's, its marker is %s's", client.Name, want, marker.language)
		}
		if marker.reason == "" || marker.imports == nil {
			t.Errorf("client %s's marker has no reason or no match", client.Name)
		}
	}
	for name := range markers {
		if !named[name] {
			t.Errorf("marker %s is no client in manifests.Clients()", name)
		}
	}
}

func TestEveryManifestKindHasALanguage(t *testing.T) {
	t.Parallel()
	for _, kind := range []manifests.Kind{manifests.Requirements, manifests.Pyproject, manifests.PackageJSON, manifests.GoMod} {
		if manifestLanguages[kind] == "" {
			t.Errorf("manifest kind %s counts as no language", kind)
		}
	}
}

func TestTheSourceSizeLimitIsThePipelineFileLimit(t *testing.T) {
	t.Parallel()
	if MaxSourceSize != catalog.MaxFileSize {
		t.Errorf("MaxSourceSize is %d, catalog.MaxFileSize %d, want them equal", MaxSourceSize, catalog.MaxFileSize)
	}
}

func TestTheMarkersMatchImportsAndNothingElse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		client, text string
		want         bool
	}{
		{"confluent-kafka", "import confluent_kafka\n", true},
		{"confluent-kafka", "  import confluent_kafka as ck\n", true},
		{"confluent-kafka", "import os, confluent_kafka.admin\n", true},
		{"confluent-kafka", "import os; import confluent_kafka\n", true},
		{"confluent-kafka", "from confluent_kafka import Consumer\n", true},
		{"confluent-kafka", "from confluent_kafka.admin import AdminClient\n", true},
		{"confluent-kafka", "\tfrom\tconfluent_kafka\timport (Consumer,\n Producer)\n", true},
		{"confluent-kafka", "# import confluent_kafka\n", false},
		{"confluent-kafka", "import os  # confluent_kafka\n", false},
		{"confluent-kafka", "import confluent_kafka_extra\n", false},
		{"confluent-kafka", "from kafka import KafkaConsumer\nprint('confluent_kafka')\n", false},
		{"confluent-kafka", "importconfluent_kafka\n", false},
		{"confluent-kafka", "from . import confluent_kafka\n", false},

		{"@confluentinc/kafka-javascript", `import { KafkaJS } from "@confluentinc/kafka-javascript";`, true},
		{"@confluentinc/kafka-javascript", "import {\n  KafkaJS,\n} from '@confluentinc/kafka-javascript'\n", true},
		{"@confluentinc/kafka-javascript", `import "@confluentinc/kafka-javascript";`, true},
		{"@confluentinc/kafka-javascript", `const kafka = await import("@confluentinc/kafka-javascript");`, true},
		{"@confluentinc/kafka-javascript", `const { Kafka } = require('@confluentinc/kafka-javascript').KafkaJS;`, true},
		{"@confluentinc/kafka-javascript", `import Kafka = require("@confluentinc/kafka-javascript");`, true},
		{"@confluentinc/kafka-javascript", `import x from "@confluentinc/kafka-javascript/lib/kafkajs";`, true},
		{"@confluentinc/kafka-javascript", `import { Kafka } from "kafkajs";`, false},
		{"@confluentinc/kafka-javascript", `const name = "@confluentinc/kafka-javascript";`, false},
		{"@confluentinc/kafka-javascript", `import x from "@confluentinc/kafka-javascript-extra";`, false},

		{"github.com/twmb/franz-go", "package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n", true},
		{"github.com/twmb/franz-go", "import kgo \"github.com/twmb/franz-go/pkg/kgo\"\n", true},
		{"github.com/twmb/franz-go", "import (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n", true},
		{"github.com/twmb/franz-go", "import (\n\t\"os\"\n\tk \"github.com/twmb/franz-go/pkg/kadm\"\n)\n", true},
		{"github.com/twmb/franz-go", "import (\n\t_ \"github.com/twmb/franz-go\"\n)\n", true},
		{"github.com/twmb/franz-go", "import \"github.com/twmb/franz-goat\"\n", false},
		{"github.com/twmb/franz-go", "import \"github.com/IBM/sarama\"\nvar s = \"github.com/twmb/franz-go/pkg/kgo\"\n", false},
		{"github.com/twmb/franz-go", "import (\n\t\"os\"\n)\n\nvar s = `\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n`\n", false},
	}
	for _, c := range cases {
		if got := markers[c.client].imports(c.text); got != c.want {
			t.Errorf("%s marker on %q: got %v, want %v", c.client, c.text, got, c.want)
		}
	}
}
