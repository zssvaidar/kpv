#!/usr/bin/env python3
"""The connectivity probe that runs inside the short-lived probe container.

It reads the connection from KPV_SOURCE_* variables (the same names the
generated runtimes read, written by internal/connectionenv), attempts a
read-only metadata fetch, and writes one small JSON document on stdout. The
document carries a code from the fixed outcome table in probe.go, when a topic
was requested whether that topic is present, and with advertisedListener the
addresses the broker advertised that this container could not reach. Those
are the only hosts it ever writes: each is host:port and matches the fixed
pattern ADVERTISED_ADDRESS below, or it is left out. It never carries a broker
message, a log line, a topic name, a path or a credential. A fixed "probe:
<code>" line is written on the real stderr, which the agent does not relay;
librdkafka's own log and anything else written to fd 2 stays in a file inside
the container until the process ends.

The check joins no consumer group, produces nothing, consumes nothing, commits
nothing and creates no topic. TCP is tried against every seed before the
Kafka client starts so that a transport failure before the seed and a failure
while reading metadata are told apart: the latter is an advertised-listener
problem, not a timeout.
"""

import base64
import json
import os
import re
import socket
import sys
import tempfile
import threading
from confluent_kafka import KafkaError, KafkaException
from confluent_kafka.admin import AdminClient

# The whole script is inside the agent's bounded run (30 s). These are the
# inner bounds; the agent's process timeout is the backstop. Addresses are
# tried at the same time, so a few dead brokers cost one bound, not one each.
SEED_SOCKET_TIMEOUT = 5.0
SEED_TIMEOUT = 10.0
METADATA_TIMEOUT = 15.0
ADVERTISED_TIMEOUT = 3.0
MAX_ADVERTISED = 8
# reach_all starts one thread per address and a broker decides how many it
# advertises, so at most this many are tried, in broker id order.
MAX_TRIED = 64

# connection.schema.json $defs/advertisedAddress, exactly. An address that
# does not match is left out of the answer, never changed.
ADVERTISED_ADDRESS = re.compile(
    r"(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9_](?:[A-Za-z0-9._-]{0,253}[A-Za-z0-9_])?)"
    r":(?:[1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])"
)
ADVERTISED_MAX_LENGTH = 261

# The part of a METADATA debug line that names one broker the seed advertised:
#   ... planner45-k3:9092/bootstrap:   Broker #0/1: 10.255.255.1:9092 NodeId 1
BROKER_LINE = re.compile(r"Broker #\d+/\d+: (\S+) NodeId (-?\d+)")
DEBUG_PREFIX = "%7|"
# A log line's thread name and the <protocol>://<broker> names it carries.
BROKER_NAMES = re.compile(r"\[thrd:[^\]\n]*\]|\b(?:sasl_plaintext|sasl_ssl|plaintext|ssl)://\S+")

AUTH_CODES = {
    KafkaError.SASL_AUTHENTICATION_FAILED,
    KafkaError.CLUSTER_AUTHORIZATION_FAILED,
    KafkaError.TOPIC_AUTHORIZATION_FAILED,
    KafkaError.GROUP_AUTHORIZATION_FAILED,
    KafkaError._AUTHENTICATION,
}
TLS_CODES = {KafkaError._SSL}
CONFIG_CODES = {KafkaError._INVALID_ARG, KafkaError.INVALID_CONFIG}

# The real stderr, kept while fd 2 points at the captured log. None until
# run() swaps them, so importing this module changes nothing.
real_stderr = None


def say(code):
    # A fixed code only, on the real stderr. The broker's own words never
    # leave this process.
    line = ("probe: " + code + "\n").encode("ascii")
    os.write(real_stderr if real_stderr is not None else 2, line)


def emit(outcome, topic=None, advertised=None):
    document = {"outcome": outcome}
    if topic is not None:
        document["topic"] = topic
    if advertised:
        document["advertised"] = advertised
    sys.stdout.write(json.dumps(document, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def fail(outcome, advertised=None):
    say(outcome)
    emit(outcome, advertised=advertised)
    raise SystemExit(0)


def split_server(server):
    if server.startswith("["):
        end = server.index("]")
        host = server[1:end]
        port = int(server[end + 2 :])
        return host, port
    host, _, text = server.rpartition(":")
    return host, int(text)


def tcp_outcome(host, port, timeout):
    try:
        with socket.create_connection((host, port), timeout=timeout):
            return "ok"
    except socket.gaierror:
        return "dns"
    except (socket.timeout, OSError):
        return "timeout"


def reach_all(addresses, socket_timeout, overall):
    """Tries every (host, port) at the same time and answers one outcome per
    address, in order: ok, dns or timeout. Name resolution ignores the socket
    timeout, so the overall deadline is what bounds the whole: an address
    with no answer by then is timeout. The threads are daemons, so one still
    stuck in a lookup does not hold the process open."""
    results = {}
    lock = threading.Lock()
    finished = threading.Event()

    def attempt(index, host, port):
        outcome = tcp_outcome(host, port, socket_timeout)
        with lock:
            results[index] = outcome
            if len(results) == len(addresses):
                finished.set()

    for index, (host, port) in enumerate(addresses):
        threading.Thread(target=attempt, args=(index, host, port), daemon=True).start()
    if addresses:
        finished.wait(overall)
    with lock:
        return [results.get(index, "timeout") for index in range(len(addresses))]


def decoded(name):
    # The PEM text, as str: confluent-kafka reads bytes in ssl.ca.pem and the
    # other PEM settings as no certificate at all. A value that is not base64
    # of UTF-8 text is a bad connection value, not an unexpected failure.
    value = os.environ.get(name)
    if not value:
        return None
    try:
        return base64.b64decode(value).decode("utf-8")
    except ValueError:
        fail("connectionValues")


def client_config():
    servers = os.environ.get("KPV_SOURCE_BOOTSTRAP_SERVERS", "")
    if not servers:
        fail("connectionValues")
    protocol = os.environ.get("KPV_SOURCE_SECURITY_PROTOCOL", "PLAINTEXT")
    config = {
        "bootstrap.servers": servers,
        "security.protocol": protocol,
        "enable.auto.commit": False,
        "enable.auto.offset.store": False,
        "socket.timeout.ms": int(METADATA_TIMEOUT * 1000),
        "metadata.request.timeout.ms": int(METADATA_TIMEOUT * 1000),
        # The seed's metadata reply is logged with the brokers it advertised,
        # also when the request then fails. Only "metadata": never "all",
        # "conf" or "security", which would log the configuration.
        "debug": "metadata",
    }
    if "SASL" in protocol:
        mechanism = os.environ.get("KPV_SOURCE_SASL_MECHANISM")
        username = os.environ.get("KPV_SOURCE_SASL_USERNAME")
        password = os.environ.get("KPV_SOURCE_SASL_PASSWORD")
        if not mechanism or not username or not password:
            fail("connectionValues")
        config["sasl.mechanism"] = mechanism
        config["sasl.username"] = username
        config["sasl.password"] = password
    if protocol in ("SSL", "SASL_SSL"):
        ca = decoded("KPV_SOURCE_TLS_CA_CERTIFICATE")
        certificate = decoded("KPV_SOURCE_TLS_CLIENT_CERTIFICATE")
        key = decoded("KPV_SOURCE_TLS_CLIENT_KEY")
        if ca is not None:
            config["ssl.ca.pem"] = ca
        if certificate is not None and key is not None:
            config["ssl.certificate.pem"] = certificate
            config["ssl.key.pem"] = key
    return servers.split(","), config


def error_code(error):
    try:
        return error.code()
    except Exception:
        return None


def classify(error, log):
    code = error_code(error)
    if code in AUTH_CODES:
        return "auth"
    if code in TLS_CODES:
        return "tls"
    if code in CONFIG_CODES:
        return "connectionValues"
    # librdkafka reports most metadata-phase failures as one generic
    # _TRANSPORT error. Its own log, captured inside this container and never
    # sent anywhere, tells a handshake failure and a rejected login apart
    # from a listener that cannot be reached. A name that does not resolve in
    # this phase is the broker's advertised host, not the seed: every seed
    # already answered TCP above, so it is an advertisedListener failure.
    # The error's own text can name a broker too ("sasl_ssl://host..."), so
    # the names are removed from it as for_classify removes them from the log.
    text = BROKER_NAMES.sub("", str(error)).lower() + "\n" + log
    if "ssl" in text or "certificate" in text or "tls" in text:
        return "tls"
    if "authentication" in text or "sasl" in text or "invalid credentials" in text:
        return "auth"
    return "advertisedListener"


def for_classify(log):
    # The METADATA debug lines, and on the lines that stay the thread name and
    # each broker's name, hold "sasl" and "ssl" on every SASL or TLS
    # connection ("[thrd:sasl_ssl://host:9092/bootstrap]: sasl_ssl://..."),
    # so classify() must see neither: only what librdkafka says happened.
    return "\n".join(
        BROKER_NAMES.sub("", line) for line in log.split("\n") if not line.startswith(DEBUG_PREFIX)
    )


def endpoint(host, port):
    try:
        return host, int(port)
    except (TypeError, ValueError):
        return None


def endpoints_from_metadata(metadata):
    found = []
    for broker_id, broker in sorted(metadata.brokers.items(), key=lambda item: item[0]):
        found.append((broker_id, endpoint(broker.host, broker.port)))
    return unique(found)


def endpoints_from_log(log):
    found = []
    for line in log.split("\n"):
        if not line.startswith(DEBUG_PREFIX):
            continue
        match = BROKER_LINE.search(line)
        if match is None:
            continue
        try:
            found.append((int(match.group(2)), endpoint(*split_server(match.group(1)))))
        except (ValueError, IndexError):
            continue
    found.sort(key=lambda item: item[0])
    return unique(found)


def unique(found):
    # One endpoint per broker id, the first seen, and no address twice.
    seen_ids = set()
    seen = set()
    endpoints = []
    for broker_id, address in found:
        if address is None or broker_id in seen_ids:
            continue
        seen_ids.add(broker_id)
        key = (address[0].lower(), address[1])
        if key in seen:
            continue
        seen.add(key)
        endpoints.append(address)
    return endpoints


def unreachable(endpoints, seeds):
    # A seed already answered TCP, so it is not tried again and does not use
    # up a place among the MAX_TRIED.
    candidates = [address for address in endpoints if (address[0].lower(), address[1]) not in seeds][:MAX_TRIED]
    outcomes = reach_all(candidates, ADVERTISED_TIMEOUT, ADVERTISED_TIMEOUT)
    return [address for address, outcome in zip(candidates, outcomes) if outcome != "ok"]


def advertised_list(addresses):
    written = []
    for host, port in addresses:
        text = ("[" + host + "]" if ":" in host else host) + ":" + str(port)
        if len(text) <= ADVERTISED_MAX_LENGTH and ADVERTISED_ADDRESS.fullmatch(text):
            written.append(text)
        if len(written) == MAX_ADVERTISED:
            break
    return written


def read_log(captured):
    # pread leaves the shared offset alone, so librdkafka threads still
    # writing to fd 2 keep appending at the end.
    descriptor = captured.fileno()
    size = os.fstat(descriptor).st_size
    return os.pread(descriptor, size, 0).decode("utf-8", "replace") if size else ""


def main(captured):
    servers, config = client_config()

    seed_addresses = []
    for server in servers:
        try:
            seed_addresses.append(split_server(server))
        except (ValueError, IndexError):
            fail("connectionValues")
    outcomes = reach_all(seed_addresses, SEED_SOCKET_TIMEOUT, SEED_TIMEOUT)
    seeds = {(host.lower(), port) for (host, port), outcome in zip(seed_addresses, outcomes) if outcome == "ok"}
    if not seeds:
        saw_other = any(outcome != "dns" for outcome in outcomes)
        fail("timeout" if saw_other else "dns")

    failure = None
    try:
        admin = AdminClient(config)
        metadata = admin.list_topics(timeout=METADATA_TIMEOUT)
    except KafkaException as error:
        failure = error.args[0]

    if failure is not None:
        log = read_log(captured)
        if error_code(failure) in AUTH_CODES | TLS_CODES | CONFIG_CODES:
            fail(classify(failure, ""))
        endpoints = endpoints_from_log(log)
        if endpoints:
            missed = unreachable(endpoints, seeds)
            if missed:
                fail("advertisedListener", advertised_list(missed))
        fail(classify(failure, for_classify(log).lower()))

    # The seed answered; now the listeners it advertises have to answer too.
    # A broker that only advertises an internal host is exactly this failure.
    missed = unreachable(endpoints_from_metadata(metadata), seeds)
    if missed:
        fail("advertisedListener", advertised_list(missed))

    requested = os.environ.get("KPV_PROBE_TOPIC", "")
    if requested:
        if requested not in metadata.topics:
            say("topicMissing")
            emit("topicMissing", "missing")
            return
        emit("ok", "present")
        return
    emit("ok")


def run():
    # librdkafka writes its diagnosis to fd 2, which points at a file inside
    # this container from here until the process ends: its threads go on
    # logging after list_topics returns. Only say()'s fixed line reaches the
    # real stderr, and an unexpected exception's text stays in the file too.
    global real_stderr
    real_stderr = os.dup(2)
    captured = tempfile.TemporaryFile()
    os.dup2(captured.fileno(), 2)
    try:
        main(captured)
    except SystemExit:
        raise
    except BaseException:
        say("unexpected")
        raise SystemExit(1)


if __name__ == "__main__":
    run()
