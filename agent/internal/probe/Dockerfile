# The connectivity probe's image (#25). It is built once per agent session
# from the same pinned Python base #20 uses for the Python runtime, and it
# installs the same Kafka client the Python and TypeScript runtimes use, at
# the version internal/runtimecontract records. Nothing user-controlled is
# copied in: the probe script arrives on stdin and the connection arrives in
# an env file at run time, so no credential can enter a layer.
FROM python:3.10.22-slim-bookworm@sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370
RUN pip install --no-cache-dir confluent-kafka==2.16.2
