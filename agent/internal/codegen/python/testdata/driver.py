# The case driver (agent/internal/codegen/casetest/CLAUDE.md): runs a
# generated runtime's broker-free core against a fake consumer and producer.
#
#   python3 -I driver.py <pipeline directory> <input.json> <report.json>
#
# The fake consumer delivers the input records in order, then sends this
# process SIGTERM; the fake producer acknowledges every produce but those of
# a record with produceRefused. The report lists what was acknowledged and
# what was committed. The generated package is imported from its path, so
# sys.path is the runtime's own to set.

import base64
import importlib
import importlib.util
import json
import os
import signal
import sys
import time

pipeline_directory, input_path, report_path = sys.argv[1:4]
package_directory = os.path.join(pipeline_directory, "generated")
spec = importlib.util.spec_from_file_location(
    "generated", os.path.join(package_directory, "__init__.py"),
    submodule_search_locations=[package_directory])
package = importlib.util.module_from_spec(spec)
sys.modules["generated"] = package
spec.loader.exec_module(package)
runtime = importlib.import_module("generated.runtime")


def decode(text):
    return None if text is None else base64.b64decode(text)


def encode(data):
    return None if data is None else base64.b64encode(data).decode("ascii")


with open(input_path, encoding="utf-8") as f:
    records = json.load(f)["records"]

produced = []
commits = {}
state = {"next": 0, "current": None, "signalled": False}


class Consumer:
    def poll(self, timeout):
        if state["next"] < len(records):
            record = records[state["next"]]
            state["next"] += 1
            state["current"] = record
            return runtime.Received(
                record["partition"], record["offset"], record["timestamp"],
                decode(record["key"]), decode(record["value"]),
                [(h["name"], decode(h["value"])) for h in record["headers"]])
        if not state["signalled"]:
            state["signalled"] = True
            os.kill(os.getpid(), signal.SIGTERM)
        time.sleep(0.005)
        return None

    def commit(self, partition, offset):
        commits[partition] = offset

    def close(self):
        pass


class Producer:
    def send(self, topic, key, value, headers, timestamp):
        current = state["current"]
        if current is not None and current.get("produceRefused"):
            raise runtime.KafkaError("produceRefused")
        produced.append({
            "topic": topic, "partition": 0, "offset": len(produced), "timestamp": timestamp,
            "key": encode(key), "value": encode(value),
            "headers": [{"name": name, "value": encode(value)} for name, value in headers],
        })

    def flush(self):
        pass


def connect(settings):
    return Consumer(), Producer()


code = 1
try:
    code = runtime.main(connect)
finally:
    with open(report_path, "w", encoding="utf-8") as f:
        json.dump({
            "produced": produced,
            "commits": [{"partition": p, "offset": o} for p, o in sorted(commits.items())],
        }, f)
if any(name == "confluent_kafka" or name.startswith("confluent_kafka.") for name in sys.modules):
    sys.stderr.write("the broker-free core imported confluent_kafka\n")
    code = 3
sys.exit(code)
