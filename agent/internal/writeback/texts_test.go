package writeback

// The source texts the cases write back into. Those named after a fixture
// are copied from that parser's testdata/fixtures.json, unchanged; the rest
// are this package's own.

// Python.
const (
	// pythonparser: "module level source and destination".
	pyModule = "from confluent_kafka import Consumer, Producer\n\nconsumer = Consumer({\"group.id\": \"g\"})\nconsumer.subscribe([\"orders\"])\nproducer = Producer({})\nproducer.produce(\"paid\", value=b\"x\")\n"
	// pythonparser: "CRLF line endings".
	pyCRLF = "from confluent_kafka import Consumer, Producer\r\nc = Consumer({})\r\n# é\r\nc.subscribe([\"in\"])\r\np = Producer({})\r\np.produce(\r\n    \"out\")\r\n"
	// pythonparser: "a UTF-8 byte-order mark".
	pyBOM = "\ufefffrom confluent_kafka import Consumer, Producer\nc = Consumer({}); c.subscribe([\"in\"])\n"
	// pythonparser: "a byte-order mark with a stage on line 1".
	pyBOMLine1 = "\ufeffimport confluent_kafka; c = confluent_kafka.Consumer({}); c.subscribe([\"in\"])\n"
	// pythonparser: "non-ASCII before a stage".
	pyBefore = "# Grüße, 注文\nfrom confluent_kafka import Consumer, Producer\ngreeting = \"héllo wörld 🎉\"\nc = Consumer({})\nc.subscribe([\"in\"])\n"
	// pythonparser: "non-ASCII inside a stage".
	pyInside = "from confluent_kafka import Consumer, Producer\nc = Consumer({})\nc.subscribe([  # заказы\n    \"orders\"])\np = Producer({})\np.produce(\"out\", value=\"ü🎉\".encode())\n"
	// pythonparser: "tabs".
	pyTabs = "from confluent_kafka import Consumer, Producer\ndef main():\n\tc = Consumer({})\n\tif True:\n\t\tc.subscribe([\"in\"])\t# é\n"
	// pythonparser: "a statement over several lines".
	pySeveral = "from confluent_kafka import Consumer, Producer\np = Producer({})\np.produce(\n    \"out\",\n    value=b\"v\",  # the payload\n)\n"
	// pythonparser: "nested in a function and a loop".
	pyNested = "from confluent_kafka import Consumer, Producer\n\n\ndef main():\n    consumer = Consumer({})\n    consumer.subscribe([\"in\"])\n    producer = Producer({})\n    while True:\n        message = consumer.poll(1.0)\n        if message is None:\n            continue\n        for _ in range(2):\n            producer.produce(\"out\", message.value())\n\n\nif __name__ == \"__main__\":\n    main()\n"
	// pythonparser: "two stages on one line".
	pyOneLine = "from confluent_kafka import Consumer, Producer\nc = Consumer({}); p = Producer({})\nc.subscribe([\"a\"]); p.produce(\"b\")\n"

	pyTwo       = "from confluent_kafka import Producer\np = Producer({})\np.produce('audit')\np.produce('paid')\n"
	pyNoNewline = "from confluent_kafka import Producer\np = Producer({})\np.produce('paid')"
	pyComment   = "from confluent_kafka import Producer\np = Producer({})\np.produce(  # 'paid' is where it goes\n    \"paid\", value=b\"paid\")\n"
	pyTabsDest  = "from confluent_kafka import Producer\ndef main():\n\tp = Producer({})\n\tif True:\n\t\tp.produce('paid')\n\t\tp.flush()\n"
)

// TypeScript.
const (
	tsHeader = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst producer = kafka.producer();\n\n"

	// tsparser: "module level source and destination".
	tsModule = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nawait consumer.subscribe({ topics: [\"orders\"] });\nawait producer.send({ topic: \"shipments\", messages: [{ value: \"x\" }] });\n"
	// tsparser: "CRLF line endings".
	tsCRLF = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\r\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\r\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\r\nconst producer = kafka.producer();\r\n\r\n// é\r\nawait consumer.subscribe({\r\n  topics: [\"orders\"],\r\n});\r\nawait producer.send({ topic: \"out\", messages: [] });\r\n"
	// tsparser: "a UTF-8 byte-order mark".
	tsBOM = "\ufeffimport { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nawait consumer.subscribe({ topics: [\"orders\"] });\n"
	// tsparser: "a byte-order mark and a stage on line 1", which has no final
	// newline.
	tsBOMLine1 = "\ufeffimport { KafkaJS } from \"@confluentinc/kafka-javascript\"; const kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } }); const consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } }); const producer = kafka.producer();  await consumer.subscribe({ topics: [\"orders\"] });"
	// tsparser: "non-ASCII inside a stage".
	tsInside = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nawait producer.send({ topic: \"zamowienia\", messages: [{ key: \"zamówienia-ü\", value: \"€\" }] }); // é\n"
	// tsparser: "non-ASCII in a string before a stage".
	tsBefore = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nconst greeting = \"zażółć gęślą jaźń\";\nawait consumer.subscribe({ topics: [\"orders\"] });\n"
	// tsparser: "tabs and a form feed".
	tsTabs = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\n\t\fawait consumer.subscribe({ topics: [\"orders\"] });\t\n"
	// tsparser: "a statement over several lines".
	tsSeveral = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nasync function run() {\n  await producer.send({\n    topic: \"shipments\",\n    messages: [\n      { key: \"k\", value: JSON.stringify({ a: 1 }) },\n    ],\n  });\n}\n"
	// tsparser: "nested in an async function and a loop".
	tsNested = "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\n\nexport async function main(): Promise<void> {\n  const kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"b:9092\"] } });\n  const consumer = kafka.consumer({ kafkaJS: { groupId: \"g\" } });\n  const producer = kafka.producer();\n  for (let i = 0; i < 3; i++) {\n    if (i > 0) {\n      await consumer.subscribe({ topics: [\"orders\"] });\n    }\n    await producer.send({ topic: \"out\", messages: [] });\n  }\n}\n"
	// tsparser: "comments and code between stages".
	tsComments = "// The service.\n/* block\n   comment */\nimport { KafkaJS } from \"@confluentinc/kafka-javascript\";\nconst kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\nconst consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\nlet count = 0;\nawait consumer.subscribe({ topics: [\"orders\"] }); // where orders come from\nconsole.log('subscribed');\n\t\f\nawait producer.send({ topic: \"audit\", messages: [] });await producer.send({ topic: \"shipments\", messages: [] });\n/* trailing */\n"

	tsTwo       = tsHeader + "await producer.send({ topic: 'audit', messages: [] });\nawait producer.send({ topic: 'shipments', messages: [] });\n"
	tsKeyFirst  = tsHeader + "await producer.send({ messages: [{ key: \"audit\", value: \"x\" }], /* \"audit\" */ topic: \"audit\" });\n"
	tsNoNewline = tsHeader + "await producer.send({ topic: \"shipments\", messages: [] });"
	tsTabsDest  = tsHeader + "async function run() {\n\tawait producer.send({ topic: \"out\", messages: [] });\n}\n"
)

// Go.
const (
	goImports = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\n"

	// goparser: "a consumer loop and a produce in its callback".
	goLoop = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\tctx := context.Background()\n\tclient, err := kgo.NewClient(kgo.SeedBrokers(\"localhost:9092\"), kgo.ConsumeTopics(\"orders\"), kgo.ConsumerGroup(\"kpv\"))\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer client.Close()\n\tfor {\n\t\tfetches := client.PollFetches(ctx)\n\t\tfetches.EachRecord(func(record *kgo.Record) {\n\t\t\tclient.Produce(ctx, &kgo.Record{Topic: \"paid\", Value: record.Value}, nil)\n\t\t})\n\t}\n}\n"
	// goparser: "a raw string topic".
	goRaw = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(`in`))\n\t_ = client\n}\n"
	// goparser: "CRLF line endings".
	goCRLF = "package main\r\n\r\nimport (\r\n\t\"context\"\r\n\r\n\t\"github.com/twmb/franz-go/pkg/kgo\"\r\n)\r\n\r\nfunc main() {\r\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\r\n\t_ = client\r\n}\r\n"
	// goparser: "non-ASCII inside a stage".
	goInside = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(context.TODO(), &kgo.Record{Topic: \"out\", Value: []byte(\"cadène\")}, nil)\n}\n"
	// goparser: "non-ASCII before a stage".
	goBefore = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\t// la cadène d'entrée\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\t_ = client\n}\n"
	// goparser: "tabs and blank lines".
	goTabs = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\t_ = client\n}\n"
	// goparser: "a produce over several lines".
	goSeveral = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(\n\t\tcontext.TODO(),\n\t\t&kgo.Record{\n\t\t\tTopic: \"out\",\n\t\t\tKey:   []byte(\"k\"),\n\t\t},\n\t\tnil,\n\t)\n}\n"
	// goparser: "ProduceSync as its own statement".
	goSync = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.ProduceSync(context.TODO(), &kgo.Record{Topic: \"out\"})\n}\n"

	goTwo       = goImports + "func main() {\n\tctx := context.Background()\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(ctx, &kgo.Record{Topic: \"audit\"}, nil)\n\tclient.Produce(ctx, &kgo.Record{Topic: `paid`}, nil)\n}\n"
	goTwoCRLF   = "package main\r\n\r\nimport (\r\n\t\"context\"\r\n\r\n\t\"github.com/twmb/franz-go/pkg/kgo\"\r\n)\r\n\r\nfunc main() {\r\n\tctx := context.Background()\r\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\r\n\tclient.Produce(ctx, &kgo.Record{Topic: \"audit\"}, nil)\r\n\tclient.Produce(ctx, &kgo.Record{Topic: `paid`}, nil)\r\n}\r\n"
	goNoNewline = goImports + "func main() {\n\tctx := context.Background()\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(ctx, &kgo.Record{Topic: \"audit\"}, nil)\n\tclient.Produce(ctx, &kgo.Record{Topic: `paid`}, nil)\n}"
	goKeyFirst  = goImports + "func main() {\n\tctx := context.Background()\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"in\"))\n\tclient.Produce(ctx, &kgo.Record{Key: []byte(\"paid\") /* \"paid\" */, Topic: \"paid\"}, nil)\n}\n"
	goBOM       = "\ufeff" + goTwo
)
