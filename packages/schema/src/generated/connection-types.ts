// Code generated from schema/connection.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/connection-types.ts is stale.
/**
 * What a connection is called, and what a pipeline's Kafka block names it by: a letter or digit, then letters, digits, dots, underscores or hyphens, at most 64 characters. Two connections may not have names that differ only in letter case. schema/pipeline.schema.json $defs/kafkaConnectionName holds the same rule, and generation fails when the two differ.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionName".
 */
export type ConnectionName = string;
/**
 * The brokers to connect to first, at least one. No entry may appear twice, compared ignoring letter case; the later one is refused at its own index (a combination rule, see the top-level description).
 *
 * @minItems 1
 * @maxItems 64
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "bootstrapServers".
 */
export type BootstrapServers = [BootstrapServer, ...BootstrapServer[]];
/**
 * One broker to connect to first, as host:port. The host is a DNS name, an IPv4 address, or an IPv6 address in brackets ([::1]:9092); the port is 1 to 65535 with no leading zero.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "bootstrapServer".
 */
export type BootstrapServer = string;
/**
 * Kafka's security.protocol. PLAINTEXT: no TLS and no SASL. SSL: TLS, no SASL. SASL_PLAINTEXT: SASL without TLS. SASL_SSL: SASL over TLS. SASL fields are allowed, and the mechanism, username and password required, exactly for SASL_PLAINTEXT and SASL_SSL; TLS fields are allowed exactly for SSL and SASL_SSL.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "securityProtocol".
 */
export type SecurityProtocol =
  'PLAINTEXT' | 'SSL' | 'SASL_PLAINTEXT' | 'SASL_SSL';
/**
 * Kafka's sasl.mechanism.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "saslMechanism".
 */
export type SaslMechanism = 'PLAIN' | 'SCRAM-SHA-256' | 'SCRAM-SHA-512';
/**
 * The SASL username. Not a credential: it is answered back.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "saslUsername".
 */
export type SaslUsername = string;
/**
 * One or more PEM CERTIFICATE blocks, as text held in the connection, never a path on disk. The agent refuses text that does not parse as certificates, with a message that does not quote it.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "certificatePem".
 */
export type CertificatePem = string;
/**
 * The SASL password, a credential: write-only, never answered.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "saslPassword".
 */
export type SaslPassword = string;
/**
 * One PEM private key block (PRIVATE KEY, RSA PRIVATE KEY or EC PRIVATE KEY), unencrypted, as text held in the connection. A credential: write-only, never answered. The agent refuses text that does not parse as a private key, with a message that does not quote it.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "privateKeyPem".
 */
export type PrivateKeyPem = string;
/**
 * A credential an update can remove.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "credentialField".
 */
export type CredentialField = 'saslPassword' | 'tlsClientKey';
/**
 * Which Kafka block of a pipeline names a connection.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionBlock".
 */
export type ConnectionBlock = 'source' | 'destination';
/**
 * Why a place could not be checked for references. parse, schema, tooLarge, link, notRegularFile, unreadable: the pipeline list has the pipeline as unreadable for that reason. rootUnavailable: the root is unavailable, so none of its pipelines was read. truncated: the root holds more entries than the list looks at, so some pipelines may not have been read.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "uncheckedReason".
 */
export type UncheckedReason =
  | 'parse'
  | 'schema'
  | 'tooLarge'
  | 'link'
  | 'notRegularFile'
  | 'unreadable'
  | 'rootUnavailable'
  | 'truncated';
/**
 * Why a connection request failed; a client branches on this, not on the message. invalid: the body is not the request sent as JSON within the size cap with each field once and spelled exactly, or its connection is not valid (problems say where). notFound: no connection has the name. duplicateName: another connection has this name, ignoring letter case. referenced: a delete or rename that some pipeline names, or that could not be fully checked; nothing was changed, and the same request with confirm true goes ahead. io: the store could not be written, or could not be read and moved aside. prerequisites: the connectivity probe could not run because a prerequisite it needs is unavailable; sentences says which, in the words of the prerequisite report.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionsErrorKind".
 */
export type ConnectionsErrorKind =
  | 'invalid'
  | 'notFound'
  | 'duplicateName'
  | 'referenced'
  | 'io'
  | 'prerequisites';
/**
 * The topic a sample is taken from, using the characters Kafka itself accepts. The agent also refuses the names '.' and '..', which Kafka reserves.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleTopic".
 */
export type SampleTopic = string;
/**
 * How a byte field of a sampled message is spelled in JSON. The only value is base64, marking standard-alphabet padded base64 that decodes to the field's exact bytes. The marker is absent exactly when the field is plain text: valid UTF-8 with no NUL byte. A marker is never present without the base64 form, and a text field never holds bytes that are not valid UTF-8 without a NUL; both pairings are held by the fixture tests, not by this schema.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampledEncoding".
 */
export type SampledEncoding = 'base64';
/**
 * How a sample's wait ended. count: the requested (or defaulted) number of messages arrived. idle: the idle window elapsed with no new message, counted from the last one received or from the start when none arrived; an idle sample with no messages means no message arrived during the window, not that the topic is empty, because sampling starts at each partition's latest end. timeout: the overall deadline elapsed first, and the messages collected by then are returned marked as partial by this outcome.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleOutcome".
 */
export type SampleOutcome = 'count' | 'idle' | 'timeout';
/**
 * Why a sample could not be taken; a client branches on this, not on the message. invalid: the body is not the request sent as JSON within the size cap with each field once and spelled exactly, or its values are not valid (problems say where, and a count above the cap names the cap). notFound: no connection has the name. topicMissing: the named topic does not exist on the cluster, told apart from a connection that could not be reached at all. dns: a broker address could not be resolved. tls: the TLS handshake or certificate handling failed. auth: the broker refused the SASL credentials. advertisedListener: the broker answered but sent the client to an advertised address that could not be used. timeout: connecting or reading metadata did not finish within the deadline. busy: too many samples are already running. io: anything else, with nothing from the underlying error.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleErrorKind".
 */
export type SampleErrorKind =
  | 'invalid'
  | 'notFound'
  | 'topicMissing'
  | 'dns'
  | 'tls'
  | 'auth'
  | 'advertisedListener'
  | 'timeout'
  | 'busy'
  | 'io';
/**
 * A Kafka topic name the connectivity probe may ask about, using the characters Kafka itself accepts. schema/pipeline.schema.json $defs/kafkaTopic holds the same rule, and generation fails when the two differ.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionTopic".
 */
export type ConnectionTopic = string;
/**
 * What the broker metadata says about the topic the request named. present: the topic exists. missing: the broker answered metadata and the topic is not in it, which is distinct from a failure to authenticate.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "probeTopicState".
 */
export type ProbeTopicState = 'present' | 'missing';
/**
 * Why a connectivity check could not reach a usable broker. dns: a bootstrap host does not resolve. timeout: no broker answered within the bounded attempt. tls: the TLS handshake or certificate check failed. auth: SASL authentication was rejected. advertisedListener: a seed answered TCP, but the metadata it advertised named a listener that could not be reached. topicMissing: the broker was reachable and authenticated, and the requested topic is absent. connectionValues: the stored connection could not be mapped to client settings. topicMissing and auth never stand for each other.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "probeFailureKind".
 */
export type ProbeFailureKind =
  | 'dns'
  | 'timeout'
  | 'tls'
  | 'auth'
  | 'advertisedListener'
  | 'topicMissing'
  | 'connectionValues';
/**
 * One address a broker advertised in its metadata, as host:port. The host is a name, an IPv4 address, or an IPv6 address in brackets; the port is 1 to 65535 with no leading zero. Unlike bootstrapServer it allows an underscore, because Docker Compose service names, which brokers often advertise, may hold one.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "advertisedAddress".
 */
export type AdvertisedAddress = string;

/**
 * Named connections to external Kafka clusters (#24), and every shape the agent's connection endpoints take and answer: GET /api/connections lists them as a ConnectionList, GET /api/connections/names answers a ConnectionNameList, POST /api/connections takes a Connection and answers a ConnectionSummary, PUT /api/connections takes a ConnectionUpdate and answers a ConnectionSummary, DELETE /api/connections takes a ConnectionDelete and answers what is left as a ConnectionList. POST /api/connections/sample takes a SampleRequest (a connection name, a topic and an optional count) and answers a SampleResult: a bounded set of live messages sampled from the topic's latest end, which outcome says how the wait ended. POST /api/connections/probe checks one stored connection in a short-lived container without sending any credential and answers a ProbeResult, or a ConnectionsError when no check could run. A request that could not be served is answered with a ConnectionsError, and a sample that could not be taken with a SampleError. A connection is kept by the agent in its own configuration directory, never in a pipeline file; a pipeline names it with the same name rule. Credentials (saslPassword, tlsClientKey) are write-only: a request may carry them, and no answer ever does, only whether each is set. The combination rules stated in the descriptions below (which fields a protocol allows and needs, a client certificate and its key going together, no bootstrap server twice) are not JSON Schema keywords, because the Zod generator drops if/then; they are implemented in agent/internal/connections/rules.go and packages/schema/src/connection-rules.ts and held to the same answers by schema/fixtures/connections.json. This file is the single source of truth for these shapes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.
 */
export interface ConnectionList {
  /**
   * Every stored connection, sorted by name ignoring letter case.
   */
  connections: ConnectionSummary[];
}
/**
 * One stored connection as the agent answers it: everything but the credentials, and for each credential only whether it is set, never its value, its length or a hash of it.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionSummary".
 */
export interface ConnectionSummary {
  name: ConnectionName;
  bootstrapServers: BootstrapServers;
  securityProtocol: SecurityProtocol;
  saslMechanism?: SaslMechanism;
  saslUsername?: SaslUsername;
  /**
   * Whether a SASL password is stored.
   */
  saslPasswordSet: boolean;
  tlsCaCertificate?: CertificatePem;
  tlsClientCertificate?: CertificatePem;
  /**
   * Whether a client private key is stored.
   */
  tlsClientKeySet: boolean;
}
/**
 * A connection record with its credentials, and the body of POST /api/connections, which creates one. Sent as Content-Type: application/json, at most 262144 bytes, each field once and spelled exactly. A SASL mechanism, username or password is allowed exactly with SASL_PLAINTEXT and SASL_SSL, which need all three; a CA certificate, client certificate or client key is allowed exactly with SSL and SASL_SSL; a client certificate and its key come together.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connection".
 */
export interface Connection {
  name: ConnectionName;
  bootstrapServers: BootstrapServers;
  securityProtocol: SecurityProtocol;
  saslMechanism?: SaslMechanism;
  saslUsername?: SaslUsername;
  saslPassword?: SaslPassword;
  tlsCaCertificate?: CertificatePem;
  tlsClientCertificate?: CertificatePem;
  tlsClientKey?: PrivateKeyPem;
}
/**
 * The body of PUT /api/connections, which changes the connection named current. Every field but the credentials is the connection as it should be, so a field left out is unset. A credential left out is kept, a credential given replaces the stored one, and a credential listed in remove is removed; an empty string is refused, and a credential both given and listed is refused. A protocol without SASL drops the stored password, and one without TLS drops the stored client key, whatever remove says. A name other than current renames the connection and keeps its credentials; a rename that some pipeline names, or that cannot be checked, is refused with a referenced error until it is sent again with confirm true. The combination rules of Connection hold for the connection this makes. Same size cap and key rules as Connection.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionUpdate".
 */
export interface ConnectionUpdate {
  current: ConnectionName;
  name: ConnectionName;
  bootstrapServers: BootstrapServers;
  securityProtocol: SecurityProtocol;
  saslMechanism?: SaslMechanism;
  saslUsername?: SaslUsername;
  saslPassword?: SaslPassword;
  tlsCaCertificate?: CertificatePem;
  tlsClientCertificate?: CertificatePem;
  tlsClientKey?: PrivateKeyPem;
  /**
   * The credentials to remove. Removing one that is not stored changes nothing.
   */
  remove?: CredentialField[];
  /**
   * True goes ahead with a rename that some pipeline names or that could not be checked, after the referenced error reported them. The pipelines keep the old name.
   */
  confirm?: boolean;
}
/**
 * The body of DELETE /api/connections. A connection some pipeline names, or whose references could not all be checked, is refused with a referenced error until it is sent again with confirm true. Same size cap and key rules as Connection.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionDelete".
 */
export interface ConnectionDelete {
  name: ConnectionName;
  /**
   * True deletes even though the referenced error reported references or unchecked pipelines. The pipelines keep the name, which then names no connection.
   */
  confirm?: boolean;
}
/**
 * The answer to GET /api/connections/names: the name of every stored connection and nothing else, sorted ignoring letter case. Empty when there are none. A pipeline block naming a connection that is not in it names a connection that does not exist.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionNameList".
 */
export interface ConnectionNameList {
  names: ConnectionName[];
}
/**
 * One way a request's connection is not valid: a JSON Pointer to the field in the request it is about, and a sentence that never quotes a credential or certificate.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionProblem".
 */
export interface ConnectionProblem {
  /**
   * A JSON Pointer into the request body, "" for the whole body.
   */
  pointer: string;
  message: string;
}
/**
 * A pipeline block that names the connection, found through the pipeline list (#48). directory is absent for a root that is itself the pipeline.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionReference".
 */
export interface ConnectionReference {
  root: string;
  directory?: string;
  pipelineId: string;
  block: ConnectionBlock;
}
/**
 * A pipeline, or a whole root, that could not be checked for references and so may name the connection. directory is absent for a whole root, or for a root that is itself the pipeline.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "uncheckedPlace".
 */
export interface UncheckedPlace {
  root: string;
  directory?: string;
  reason: UncheckedReason;
}
/**
 * The answer to a connection request that could not be served: a kind and a fixed sentence for it, and nothing from the underlying error and no credential. invalid carries problems, each naming the field it is about. referenced carries references and unchecked, at least one of them non-empty. prerequisites carries one sentence per unavailable prerequisite and nothing else.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "connectionsError".
 */
export interface ConnectionsError {
  error: ConnectionsErrorKind;
  /**
   * A sentence for a person, the same for every request with this kind.
   */
  message: string;
  /**
   * For invalid, every way the request's connection is not valid; empty when the body itself could not be read.
   */
  problems?: ConnectionProblem[];
  /**
   * For referenced, every pipeline block that names the connection.
   */
  references?: ConnectionReference[];
  /**
   * For referenced, every pipeline or root that could not be checked.
   */
  unchecked?: UncheckedPlace[];
  /**
   * For prerequisites, one fixed sentence per unavailable prerequisite, Docker first; empty for every other kind.
   */
  sentences?: string[];
}
/**
 * One header of a sampled message, in the order the record carries it. A header present with a null value is not an absent header, and an empty value is not a null one.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampledHeader".
 */
export interface SampledHeader {
  name: string;
  /**
   * The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes.
   */
  value: string | null;
  valueEncoding?: SampledEncoding;
}
/**
 * One message sampled live from a topic (#26): its key, payload, headers, timestamp, partition and offset, exactly as the record carries them, with two honesty fields. truncated is true exactly when the payload was longer than the sampler's per-payload cap, in which case value holds only the first cap-many bytes (spelled per valueEncoding). valueBytes is always the payload's original length in bytes, so an untruncated message's valueBytes is the length of the bytes its value spells. A null key is not an empty key, and a payload is never null: an empty payload is the empty string with valueBytes 0. The encoding pairings sampledEncoding states, and these two, are held by the fixture tests.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampledMessage".
 */
export interface SampledMessage {
  /**
   * The record key's bytes, spelled per keyEncoding. Null when the record has no key; the empty string when it has a key of no bytes.
   */
  key: string | null;
  keyEncoding?: SampledEncoding;
  /**
   * The record payload's bytes (its first cap-many bytes when truncated is true), spelled per valueEncoding. Never null.
   */
  value: string;
  valueEncoding?: SampledEncoding;
  /**
   * The record's headers in order, repeated names included; empty when it has none.
   */
  headers: SampledHeader[];
  /**
   * The record's timestamp, RFC 3339 in UTC with millisecond precision.
   */
  timestamp: string;
  partition: number;
  offset: number;
  /**
   * True when the payload exceeded the per-payload cap and value holds only its first cap-many bytes.
   */
  truncated: boolean;
  /**
   * The payload's original length in bytes, before any truncation.
   */
  valueBytes: number;
}
/**
 * The body of POST /api/connections/sample: the stored connection to sample through, the topic, and how many live messages to wait for. Sent as Content-Type: application/json, at most 8192 bytes, each field once and spelled exactly. count is optional: absent means the server's default (10). A count above the server's cap (100) is refused invalid with the cap in the sentence, never silently clamped, and a count below 1 is likewise invalid.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleRequest".
 */
export interface SampleRequest {
  name: ConnectionName;
  topic: SampleTopic;
  count?: number;
}
/**
 * The answer to a sample that ran: the messages collected, in the order the consumer delivered them, and how the wait ended. An idle result on an existing topic may hold no messages and is never an error.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleResult".
 */
export interface SampleResult {
  messages: SampledMessage[];
  outcome: SampleOutcome;
}
/**
 * The answer to a sample request that could not be served: a kind and a fixed sentence for it, and nothing from the underlying error and no credential. invalid carries problems, each naming the field it is about. A message payload is user data and is returned as-is in a SampleResult; that is sampling's point, and no connection credential is ever in either answer.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "sampleError".
 */
export interface SampleError {
  error: SampleErrorKind;
  /**
   * A sentence for a person, the same for every request with this kind.
   */
  message: string;
  /**
   * For invalid, every way the request is not valid; empty when the body itself could not be read.
   */
  problems?: ConnectionProblem[];
}
/**
 * The body of POST /api/connections/probe: the stored connection to check, and optionally the topic whose metadata the check asks for. No credential is ever sent: the check uses the connection as stored.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "probeRequest".
 */
export interface ProbeRequest {
  name: ConnectionName;
  topic?: ConnectionTopic;
}
/**
 * One failed check, in fixed words: the kind a client branches on and a sentence for a person that never quotes broker text, a host, a path or a credential.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "probeFailure".
 */
export interface ProbeFailure {
  kind: ProbeFailureKind;
  /**
   * A sentence for a person, the same for every check with this kind.
   */
  message: string;
}
/**
 * The answer to a connectivity check that ran (whether or not it reached a broker). reachable says a broker answered at the transport level; authenticated says the connection's credentials, or no credentials when the protocol needs none, were accepted. topic is present exactly when the request named one and the broker metadata could be read. failure is present exactly when the check did not fully succeed; a reachable and authenticated check with a missing requested topic carries topicMissing as its failure and topic missing. checkedWith names the client that made the check, because a Python and TypeScript deploy share librdkafka while a Go deploy uses franz-go. advertised is present only with the kind advertisedListener, when the addresses the broker advertised could be read: the ones the container could not reach. reachableFromHost is present only with dns and timeout: whether a bootstrap address that no broker answered inside the container accepted a TCP connection from the computer the agent runs on. The failure sentence stays fixed and never holds an address; these two fields carry the facts beside it.
 *
 * This interface was referenced by `ConnectionList`'s JSON-Schema
 * via the `definition` "probeResult".
 */
export interface ProbeResult {
  reachable: boolean;
  authenticated: boolean;
  topic?: ProbeTopicState;
  failure?: ProbeFailure;
  /**
   * The client and versions the check used, for example confluent-kafka 2.16.2 (librdkafka 2.16.0), Python. It never claims the check predicts the Go runtime, which uses franz-go.
   */
  checkedWith: string;
  /**
   * Only with the kind advertisedListener: the addresses the broker told the client to use and the container could not reach, in broker id order. Absent when they could not be read.
   *
   * @minItems 1
   * @maxItems 8
   */
  advertised?:
    | [AdvertisedAddress]
    | [AdvertisedAddress, AdvertisedAddress]
    | [AdvertisedAddress, AdvertisedAddress, AdvertisedAddress]
    | [
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
      ]
    | [
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
      ]
    | [
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
      ]
    | [
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
      ]
    | [
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
        AdvertisedAddress,
      ];
  /**
   * Only with the kinds dns and timeout, when no bootstrap address answered inside the container: whether one of them accepted a TCP connection from the computer the agent runs on. true does not prove that a Kafka broker is there, only that something listens at that address outside Docker's network.
   */
  reachableFromHost?: boolean;
}
