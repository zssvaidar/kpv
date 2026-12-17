#!/usr/bin/env python3
"""The connectivity probe that runs inside the short-lived probe container.

It reads the connection from KPV_SOURCE_* variables (the same names the
generated runtimes read, written by internal/connectionenv), attempts a
read-only metadata fetch, and writes one small JSON document on stdout. The
document carries a code from the fixed outcome table in probe.go and, when a
topic was requested, whether that topic is present; it never carries a broker
message, a host, a path or a credential. A controlled code may also be written
on stderr, which the agent does not relay.

The check joins no consumer group, produces nothing, consumes nothing, commits
nothing and creates no topic. TCP is tried against every seed before the
Kafka client starts so that a transport failure before the seed and a failure
while reading metadata are told apart: the latter is an advertised-listener
problem, not a timeout.
"""

import base64
import json
import os
import socket
import sys
import tempfile
from confluent_kafka import KafkaError, KafkaException
from confluent_kafka.admin import AdminClient

# The whole script is inside the agent's bounded run. These are the inner
# bounds; the agent's process timeout is the backstop.
TCP_TIMEOUT = 5.0
METADATA_TIMEOUT = 15.0
ADVERTISED_TIMEOUT = 3.0

AUTH_CODES = {
    KafkaError.SASL_AUTHENTICATION_FAILED,
    KafkaError.CLUSTER_AUTHORIZATION_FAILED,
    KafkaError.TOPIC_AUTHORIZATION_FAILED,
    KafkaError.GROUP_AUTHORIZATION_FAILED,
    KafkaError._AUTHENTICATION,
}
TLS_CODES = {KafkaError._SSL}
CONFIG_CODES = {KafkaError._INVALID_ARG, KafkaError.INVALID_CONFIG}


def emit(outcome, topic=None):
    document = {"outcome": outcome}
    if topic is not None:
        document["topic"] = topic
    sys.stdout.write(json.dumps(document, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def fail(outcome):
    # A fixed code only. The broker's own words never leave this process.
    sys.stderr.write("probe: " + outcome + "\n")
    emit(outcome)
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


def decoded(name):
    value = os.environ.get(name)
    return base64.b64decode(value) if value else None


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


def classify(error, log):
    code = None
    try:
        code = error.code()
    except Exception:
        code = None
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
    text = str(error).lower() + "\n" + log
    if "ssl" in text or "certificate" in text or "tls" in text:
        return "tls"
    if "authentication" in text or "sasl" in text or "invalid credentials" in text:
        return "auth"
    return "advertisedListener"


def main():
    servers, config = client_config()

    seeds = []
    saw_dns = False
    saw_other = False
    for server in servers:
        try:
            host, port = split_server(server)
        except (ValueError, IndexError):
            fail("connectionValues")
        outcome = tcp_outcome(host, port, TCP_TIMEOUT)
        if outcome == "ok":
            seeds.append((host.lower(), port))
        elif outcome == "dns":
            saw_dns = True
        else:
            saw_other = True
    if not seeds:
        fail("dns" if saw_dns and not saw_other else "timeout")

    # librdkafka writes its diagnosis to stderr, which is captured here so
    # this script can classify it. It never leaves the container: only the
    # fixed code does.
    log = ""
    failure = None
    saved = os.dup(2)
    captured = tempfile.TemporaryFile()
    os.dup2(captured.fileno(), 2)
    try:
        admin = AdminClient(config)
        metadata = admin.list_topics(timeout=METADATA_TIMEOUT)
    except KafkaException as error:
        failure = error.args[0]
    except Exception:
        # Nothing from an unexpected exception reaches the agent.
        failure = None
        log = "unexpected"
    finally:
        os.dup2(saved, 2)
        os.close(saved)
        captured.seek(0)
        log = captured.read().decode("utf-8", "replace").lower()
        captured.close()
    if failure is not None:
        fail(classify(failure, log))
    if log == "unexpected":
        fail("advertisedListener")

    # The seed answered; now the listeners it advertises have to answer too.
    # A broker that only advertises an internal host is exactly this failure.
    for broker in metadata.brokers.values():
        host = broker.host
        port = broker.port
        if (host.lower(), port) in seeds:
            continue
        if tcp_outcome(host, port, ADVERTISED_TIMEOUT) != "ok":
            fail("advertisedListener")

    requested = os.environ.get("KPV_PROBE_TOPIC", "")
    if requested:
        if requested not in metadata.topics:
            sys.stderr.write("probe: topicMissing\n")
            emit("topicMissing", "missing")
            return
        emit("ok", "present")
        return
    emit("ok")


if __name__ == "__main__":
    main()
