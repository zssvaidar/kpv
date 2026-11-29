# The end-to-end test's Kafka side, run with the virtual environment's
# python, which has the generated requirements installed:
#
#   python e2e.py setup <bootstrap> <source> <destination> <partitions>
#   python e2e.py consume <bootstrap> <destination>
#   python e2e.py committed <bootstrap> <group> <source>

import base64
import json
import sys
import time
import uuid

import confluent_kafka
from confluent_kafka.admin import AdminClient, NewTopic


def setup(bootstrap, source, destination, partitions):
    admin = AdminClient({"bootstrap.servers": bootstrap})
    futures = admin.create_topics([
        NewTopic(source, num_partitions=1, replication_factor=1),
        NewTopic(destination, num_partitions=int(partitions), replication_factor=1),
    ])
    for future in futures.values():
        future.result(30)
    producer = confluent_kafka.Producer({"bootstrap.servers": bootstrap})
    for value in ({"kind": "refund", "price": 1, "quantity": 1},
                  {"kind": "order", "price": 2.5, "quantity": 4}):
        producer.produce(source, key=b"customer-42", value=json.dumps(value).encode(),
                         headers=[("trace", b"t-1"), ("bin", b"\x00\xff")], timestamp=1767225600000)
    if producer.flush(30) != 0:
        sys.exit("the setup messages were not delivered")


def consume(bootstrap, destination):
    consumer = confluent_kafka.Consumer({
        "bootstrap.servers": bootstrap, "group.id": "e2e-" + uuid.uuid4().hex,
        "auto.offset.reset": "earliest",
    })
    consumer.subscribe([destination])
    deadline = time.time() + 90
    try:
        while time.time() < deadline:
            message = consumer.poll(0.5)
            if message is None or message.error():
                continue
            json.dump({
                "key": base64.b64encode(message.key()).decode(),
                "value": json.loads(message.value()),
                "headers": [[n, base64.b64encode(v).decode()] for n, v in (message.headers() or [])],
                "partition": message.partition(),
                "timestamp": message.timestamp()[1],
            }, sys.stdout)
            # A second record would be the filtered one leaking through.
            extra = consumer.poll(3)
            if extra is not None and not extra.error():
                sys.exit("a second record reached the destination")
            return
    finally:
        consumer.close()
    sys.exit("nothing reached the destination")


def committed(bootstrap, group, source):
    consumer = confluent_kafka.Consumer({"bootstrap.servers": bootstrap, "group.id": group})
    try:
        [partition] = consumer.committed([confluent_kafka.TopicPartition(source, 0)], timeout=30)
        print(partition.offset)
    finally:
        consumer.close()


{"setup": setup, "consume": consume, "committed": committed}[sys.argv[1]](*sys.argv[2:])
