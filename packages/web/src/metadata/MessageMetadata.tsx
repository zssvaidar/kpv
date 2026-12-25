// One sampled message's metadata (#31), display only: the Kafka band
// (partition, offset, timestamp) and then the message's own key and headers.
// Nothing here is a control and nothing is decoded: base64 is shown as it
// came and marked. The payload is not shown here; that is #30's.

import type { SampledMessage } from '@kpv/schema';

import { headerRows, timestampWords, valueView } from './render.ts';
import type { ValueView } from './render.ts';
import { metadataWords } from './words.ts';

function KeyValue(props: { view: ValueView }) {
  const { view } = props;
  switch (view.kind) {
    case 'null':
      return <em>{metadataWords.nullKey}</em>;
    case 'empty':
      return <em>{metadataWords.emptyKey}</em>;
    case 'text':
      return <code>{view.text}</code>;
    case 'base64':
      return (
        <>
          <code>{view.text}</code> <small>{metadataWords.base64}</small>
        </>
      );
  }
}

function HeaderValue(props: { view: ValueView }) {
  const { view } = props;
  switch (view.kind) {
    case 'null':
      return <em>{metadataWords.noValue}</em>;
    case 'empty':
      return <code aria-label="empty value"></code>;
    case 'text':
      return <code>{view.text}</code>;
    case 'base64':
      return (
        <>
          <code>{view.text}</code> <small>{metadataWords.base64}</small>
        </>
      );
  }
}

export function MessageMetadata(props: { message: SampledMessage }) {
  const { message } = props;
  const key = valueView(message.key, message.keyEncoding);
  const headers = headerRows(message.headers);
  const binary =
    key.kind === 'base64' ||
    headers.some((header) => header.value.kind === 'base64');
  return (
    <div className="message-metadata">
      <section className="metadata-kafka" aria-label={metadataWords.band}>
        <h3>{metadataWords.band}</h3>
        <dl>
          <dt>{metadataWords.partition}</dt>
          <dd>{message.partition}</dd>
          <dt>{metadataWords.offset}</dt>
          <dd>{message.offset}</dd>
          <dt>{metadataWords.timestamp}</dt>
          <dd>
            {timestampWords(message.timestamp)}{' '}
            <small>{metadataWords.timestampType}</small>
          </dd>
        </dl>
      </section>
      <section className="metadata-message" aria-label={metadataWords.message}>
        <h3>{metadataWords.message}</h3>
        <dl>
          <dt>{metadataWords.key}</dt>
          <dd>
            <KeyValue view={key} />
          </dd>
          <dt>{metadataWords.headers}</dt>
          <dd>
            {headers.length === 0 ? (
              <span>{metadataWords.noHeaders}</span>
            ) : (
              <ol>
                {headers.map((header, index) => (
                  <li key={index}>
                    <code>{header.name}</code>{' '}
                    <HeaderValue view={header.value} />
                  </li>
                ))}
              </ol>
            )}
          </dd>
        </dl>
        {binary ? <p>{metadataWords.notDecoded}</p> : null}
      </section>
    </div>
  );
}
