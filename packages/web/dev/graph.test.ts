// The pipeline graph as a browser draws it: the dev setup against a
// real agent, a real project on disk, and the page opened in headless Chrome.
// The other tests render components to a string, where a graph that a browser
// draws 0 px high looks the same as one it draws in full; this one measures
// what is on screen, for an opened pipeline and for an imported one.
//
// It measures React Flow's own root (`.react-flow`), not `.pipeline-graph`:
// React Flow takes a percentage of its parent's height, so with no definite
// height above it the root is 0 px high and nothing is drawn, while
// `.pipeline-graph` still has its min-height and every node still has a box
// and computed visibility "visible". Each node is checked to lie inside the
// root's box and the graph area's, and to be what the browser hits at its
// centre.
//
// It also measures the shell in a small window: the page itself must not
// scroll, only its panels.
//
// The agent gets a scratch HOME and XDG_CONFIG_HOME, as in import.test.ts,
// and the project, Vite's cache and Chrome's profile are inside that home too.
// A stand-in `docker` is first on the agent's PATH, in that home: it answers
// the deploy's prerequisites and nothing else, so a deploy the validation
// refuses reaches no real Docker (#36).
// Without Chrome the cases are skipped, except under CI, where they fail.
//
// A wait that times out reports what led up to it and what the page shows:
// from the start of the dev server on, every message Vite sends the page, every
// request for the document and every response of 400 or above are recorded,
// each with the milliseconds since recording began; the page's navigation type,
// age, text, buttons and requests to `/api` are read when the wait gives up.
// Nothing recorded or read is a URL or a query string, because the URL the page
// is opened with carries the session token, and the token is replaced in the
// final text as a last guard.

import {
  chmod,
  mkdir,
  mkdtemp,
  readFile,
  rm,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import type { IncomingMessage, ServerResponse } from 'node:http';

import { createAgentClient } from '../src/api/client.ts';
import { findChrome, startChrome, type ChromePage } from './chrome.ts';
import { startDev, type DevSetup } from './dev-server.ts';

/** Building the agent and starting Vite take a while on a cold cache. */
const startTimeout = 180_000;
const caseTimeout = 60_000;
/** How long a click target or a view may take to appear. */
const appearTimeout = 30_000;
/** The view is fitted after the first paint, so the check is polled. */
const drawnTimeout = 10_000;
/**
 * The first load is tried up to loadAttempts times, each given loadTimeout to
 * render; three of them fit inside startTimeout.
 */
const loadTimeout = 20_000;
const loadAttempts = 3;

const chromeBinary = findChrome();
const inCI = Boolean(process.env['CI']);

/** The importable directory: two unsupported code blocks, a source and a destination. */
const orders: Record<string, string> = {
  'orders/requirements.txt': 'confluent-kafka==2.6.0\n',
  'orders/main.py': `from confluent_kafka import Consumer, Producer

consumer = Consumer({"bootstrap.servers": "localhost:9092"})
producer = Producer({"bootstrap.servers": "localhost:9092"})

consumer.subscribe(["orders"])


def forward(message):
    producer.produce("billing", message.value())
`,
};

/**
 * The docker command the agent finds first: it answers the deploy's
 * prerequisites, `info` and `compose version`, and fails anything else.
 */
const dockerScript = `#!/bin/sh
case "$*" in
  info*) echo 29.0 ;;
  'compose version') echo 'Docker Compose version v5.0' ;;
  *) exit 1 ;;
esac
exit 0
`;

/** The shared fixture with every block type: six blocks. */
async function everyBlockType(): Promise<unknown> {
  const text = await readFile(
    new URL('../../../schema/fixtures/pipelines.json', import.meta.url),
    'utf8',
  );
  const shared = JSON.parse(text) as {
    valid: { name: string; pipeline: unknown }[];
  };
  const found = shared.valid.find((f) => f.name === 'every-block-type');
  if (found === undefined) {
    throw new Error('schema/fixtures/pipelines.json has no "every-block-type"');
  }
  return found.pipeline;
}

/** An expression that clicks the element `find` yields, once it is there and enabled. */
const clickWhenReady = (find: string) => `(() => {
  const element = ${find};
  if (!element || element.disabled) return false;
  element.click();
  return true;
})()`;

const buttonNamed = (name: string) =>
  `[...document.querySelectorAll('button')].find((b) => b.textContent.trim() === ${JSON.stringify(name)} && !b.disabled)`;

/** What happened since the dev server started, each line led by its milliseconds. */
const events: string[] = [];
let recordingSince = 0;

function record(what: string): void {
  events.push(`${Math.round(performance.now() - recordingSince)} ${what}`);
}

/**
 * Records every message Vite sends the page, by its type only, and, from a
 * handler ahead of Vite's own, every request for the document and every
 * response of 400 or above, by path without its query. The path and the token
 * flag are read before Vite rewrites `req.url`.
 */
function startRecording(setup: DevSetup): void {
  recordingSince = performance.now();
  const hot = setup.vite.environments.client.hot as unknown as {
    send: (...args: unknown[]) => void;
  };
  const send = hot.send;
  hot.send = (...args: unknown[]) => {
    try {
      const first = args[0];
      const type =
        typeof first === 'string'
          ? 'custom'
          : String((first as { type?: unknown } | undefined)?.type);
      record(`vite sends ${type}`);
    } finally {
      send.apply(hot, args);
    }
  };
  setup.vite.middlewares.stack.unshift({
    route: '',
    handle: (req: IncomingMessage, res: ServerResponse, next: () => void) => {
      let path = '(unreadable)';
      let token = false;
      try {
        const url = new URL(req.url ?? '', 'http://localhost');
        path = url.pathname;
        token = url.searchParams.has('token');
      } catch {
        // The path stays unreadable; the request still goes on.
      }
      if (path === '/') record(`document, token: ${token}`);
      res.on('finish', () => {
        if (res.statusCode >= 400) record(`${res.statusCode} ${path}`);
      });
      next();
    },
  });
}

/** What the page shows, without a URL: its text, buttons and `/api` requests. */
const pageSnapshot = `(() => {
  const root = document.getElementById('root');
  return {
    navigation: performance.getEntriesByType('navigation')[0]?.type ?? null,
    now: Math.round(performance.now()),
    rootChildren: root ? root.childElementCount : null,
    text: (document.body?.innerText ?? '').replace(/\\s+/g, ' ').trim().slice(0, 900),
    buttons: [...document.querySelectorAll('button')].map((b) => ({
      text: b.textContent.trim(),
      disabled: b.disabled,
    })),
    api: performance.getEntriesByType('resource').flatMap((entry) => {
      const path = new URL(entry.name).pathname;
      if (!path.startsWith('/api')) return [];
      return [{
        path,
        status: entry.responseStatus,
        start: Math.round(entry.startTime),
        duration: Math.round(entry.duration),
      }];
    }),
  };
})()`;

/**
 * `page.waitFor`, but a timeout fails with the recorded events and what the
 * page shows after its own message. A snapshot that cannot be taken is named
 * in its place and does not hide the timeout.
 */
async function waitFor<T>(
  page: ChromePage,
  expression: string,
  what: string,
  timeoutMs: number,
): Promise<T> {
  try {
    return await page.waitFor<T>(expression, what, timeoutMs);
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    if (!message.startsWith('timed out after ')) throw err;
    let snapshot: string;
    try {
      snapshot = JSON.stringify(await page.evaluate(pageSnapshot), null, 2);
    } catch (snapshotErr) {
      snapshot = `no snapshot: ${snapshotErr instanceof Error ? snapshotErr.message : String(snapshotErr)}`;
    }
    const text = `${message}\nevents (ms since recording began):\n${events.map((e) => `  ${e}`).join('\n') || '  none'}\npage: ${snapshot}`;
    const token = dev?.agent.token;
    // No cause: it would be printed without passing the token guard.
    // eslint-disable-next-line preserve-caught-error
    throw new Error(token ? text.replaceAll(token, '<token>') : text);
  }
}

interface Measurement {
  problems: string[];
  [detail: string]: unknown;
}

/**
 * Measures the graph whose root matches `selector`, after scrolling it to the
 * middle of the view so the page's fonts do not decide what is on screen.
 */
const measureGraph = (selector: string, expected: number) => `(() => {
  const problems = [];
  const graph = document.querySelector(${JSON.stringify(selector)});
  if (!graph) return { problems: ['no ${selector} on the page'] };
  graph.scrollIntoView({ block: 'center' });
  const flow = graph.querySelector('.react-flow');
  const area = document.querySelector('.graph-area');
  if (!flow || !area) return { problems: ['no .react-flow or .graph-area'] };
  const box = (element) => {
    const b = element.getBoundingClientRect();
    return { left: Math.round(b.left), top: Math.round(b.top), right: Math.round(b.right), bottom: Math.round(b.bottom) };
  };
  const inside = (inner, outer) =>
    inner.left >= outer.left - 1 && inner.top >= outer.top - 1 &&
    inner.right <= outer.right + 1 && inner.bottom <= outer.bottom + 1;
  const flowBox = box(flow);
  const areaBox = box(area);
  const width = flowBox.right - flowBox.left;
  const height = flowBox.bottom - flowBox.top;
  if (width < 200 || height < 200) {
    problems.push('.react-flow is ' + width + ' px wide and ' + height + ' px high, under 200 px');
  }
  const nodes = [...flow.querySelectorAll('.react-flow__node')];
  if (nodes.length !== ${expected}) {
    problems.push(nodes.length + ' nodes, not ${expected}');
  }
  const nodeBoxes = nodes.map((node) => {
    const b = box(node);
    const id = node.getAttribute('data-id');
    if (!inside(b, flowBox)) problems.push('node ' + id + ' is outside .react-flow');
    if (!inside(b, areaBox)) problems.push('node ' + id + ' is outside .graph-area');
    const hit = document.elementFromPoint((b.left + b.right) / 2, (b.top + b.bottom) / 2);
    if (!hit || !node.contains(hit)) problems.push('node ' + id + ' is not what is at its centre');
    return { id, ...b };
  });
  return { problems, view: [innerWidth, innerHeight], area: areaBox, flow: flowBox, nodes: nodeBoxes };
})()`;

/** Polls the measurement until it finds nothing wrong, or fails with the last one. */
async function expectGraphDrawn(
  page: ChromePage,
  selector: string,
  expected: number,
): Promise<void> {
  const deadline = Date.now() + drawnTimeout;
  for (;;) {
    const last = await page.evaluate<Measurement>(
      measureGraph(selector, expected),
    );
    if (last.problems.length === 0) return;
    if (Date.now() >= deadline) {
      throw new Error(
        `the graph was not drawn within ${drawnTimeout} ms: ${last.problems.join('; ')}\nlast measurement: ${JSON.stringify(last)}`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}

/**
 * Opens the page until #root has a child, with a fresh navigation each time.
 * On a cold Vite cache under a loaded machine the first load was seen to stay
 * blank for 30 s, and a fresh navigation recovered; the cause is not known.
 * Neither the URL nor anything holding it goes into an error, because the URL
 * carries the session token. A reload would not do: the page removes the token
 * from its URL. For the same reason a page that reloaded without its token
 * also passes this check, since it renders its "Not authorized" view.
 */
async function loadOnce(page: ChromePage, url: string): Promise<void> {
  let last = '';
  for (let attempt = 1; attempt <= loadAttempts; attempt++) {
    try {
      await page.navigate(url);
      await waitFor(
        page,
        `!!document.getElementById('root')?.firstElementChild`,
        'the page to render',
        loadTimeout,
      );
      return;
    } catch (err) {
      last = err instanceof Error ? err.message : String(err);
    }
  }
  throw new Error(
    `the page did not render in ${loadAttempts} attempts; last: ${last}`,
  );
}

/**
 * Measures the shell around the directory picker in a window too small for
 * the side panel's content. Only the panel may scroll. A `.visually-hidden`
 * span is absolutely positioned, so the panel clips it only when its
 * containing block is the panel or inside it. That a hidden span lies below
 * the window is checked first: otherwise the page would have the right height
 * with the defect too.
 */
const measureSidePanel = `(() => {
  const problems = [];
  const panel = document.querySelector('.side-panel');
  const hidden = [...document.querySelectorAll('.side-panel .picker-root .visually-hidden')];
  if (!panel || hidden.length !== 2) {
    return { problems: ['no side panel, or ' + hidden.length + ' hidden spans in it, not 2'] };
  }
  const page = document.documentElement;
  const panelBottom = Math.round(panel.getBoundingClientRect().bottom);
  const hiddenBottoms = hidden.map((span) => Math.round(span.getBoundingClientRect().bottom));
  if (panel.scrollTop !== 0 || Math.max(...hiddenBottoms) <= innerHeight) {
    problems.push('no hidden span is below the window, so this proves nothing');
  }
  if (page.scrollHeight > page.clientHeight) {
    problems.push('the page is ' + page.scrollHeight + ' px high in a window of ' + page.clientHeight + ' px');
  }
  return { problems, view: [innerWidth, innerHeight], pageHeight: page.scrollHeight, panelBottom, hiddenBottoms };
})()`;

let home: string | null = null;
let dev: DevSetup | null = null;
let chrome: ChromePage | null = null;

describe.skipIf(chromeBinary === null && !inCI)(
  'the pipeline graph and the shell in Chrome',
  () => {
    beforeAll(async () => {
      if (chromeBinary === null) {
        throw new Error(
          'Chrome was not found on PATH (google-chrome, google-chrome-stable or chromium), and CI must run this test',
        );
      }
      home = await mkdtemp(join(tmpdir(), 'kpv-graph-home-'));
      const project = join(home, 'project');
      for (const [path, text] of Object.entries(orders)) {
        const file = join(project, path);
        await mkdir(join(file, '..'), { recursive: true });
        await writeFile(file, text);
      }
      // JSON is YAML, so the fixture is written as it is.
      await mkdir(join(project, 'saved'));
      await writeFile(
        join(project, 'saved', 'pipeline.yaml'),
        JSON.stringify(await everyBlockType(), null, 2),
      );
      const bin = join(home, 'bin');
      await mkdir(bin);
      await writeFile(join(bin, 'docker'), dockerScript);
      await chmod(join(bin, 'docker'), 0o755);

      dev = await startDev({
        port: 0,
        agentLog: () => undefined,
        environment: {
          PATH: `${bin}:${process.env['PATH'] ?? ''}`,
          HOME: home,
          XDG_CONFIG_HOME: join(home, '.config'),
        },
        cacheDir: join(home, 'vite'),
      });
      startRecording(dev);
      const { agent } = dev;
      const client = createAgentClient(agent.token, {
        origin: agent.origin,
        // The Origin header a browser adds; nothing else.
        fetch: (input, init) =>
          fetch(input, {
            ...init,
            headers: { ...init?.headers, Origin: agent.origin },
          }),
        WebSocket: class {
          constructor() {
            throw new Error('the client here opens no channel');
          }
        } as unknown as new (url: string) => WebSocket,
      });
      const authorized = await client.authorizeRoot(project);
      if (authorized.kind !== 'ok') {
        throw new Error('the project root was not authorized');
      }

      chrome = await startChrome(chromeBinary, join(home, 'chrome'));
      await loadOnce(chrome, dev.openUrl);
    }, startTimeout);

    afterAll(async () => {
      try {
        await chrome?.stop();
        await dev?.stop();
      } finally {
        if (home !== null) {
          await rm(home, { recursive: true, force: true, maxRetries: 5 });
        }
      }
    }, startTimeout);

    it(
      'draws an opened pipeline',
      async () => {
        const page = chrome!;
        await page.navigate(dev!.openUrl);
        await waitFor(
          page,
          clickWhenReady(buttonNamed('Open')),
          'the Open button',
          appearTimeout,
        );
        await waitFor(
          page,
          `!!document.querySelector('.pipeline-graph')`,
          'the opened graph',
          appearTimeout,
        );
        await expectGraphDrawn(page, '.pipeline-graph', 6);
      },
      caseTimeout,
    );

    it(
      'marks the block a refused deploy names, and selects it from the list',
      async () => {
        const page = chrome!;
        await page.navigate(dev!.openUrl);
        await waitFor(
          page,
          clickWhenReady(buttonNamed('Open')),
          'the Open button',
          appearTimeout,
        );
        await waitFor(
          page,
          `!!document.querySelector('.pipeline-graph .react-flow__node')`,
          'the opened graph',
          appearTimeout,
        );
        await waitFor(
          page,
          clickWhenReady(
            `[...document.querySelectorAll('.deploy-summary button')].find((b) => b.textContent.trim() === 'Deploy' && !b.disabled)`,
          ),
          'the Deploy button',
          appearTimeout,
        );
        await waitFor(
          page,
          `(document.querySelector('.deploy-summary')?.textContent ?? '').includes('Last run: 2 errors')`,
          'the refused deploy’s count in the summary',
          appearTimeout,
        );
        await waitFor(
          page,
          clickWhenReady(buttonNamed('Logs and controls')),
          'the Logs and controls button',
          appearTimeout,
        );
        const listed = await waitFor<{ level: string; text: string }[]>(
          page,
          `(() => {
            const items = [...document.querySelectorAll('.deploy-findings li')];
            return items.length === 0 ? null : items.map((li) => ({
              level: li.getAttribute('data-level'),
              text: li.textContent.replace(/\\s+/g, ' ').trim(),
            }));
          })()`,
          'the findings list',
          appearTimeout,
        );
        expect(listed).toEqual([
          {
            level: 'error',
            text: "Error apply-discounts: this custom-code step's entrypoint does not start with an upper-case letter, which Go needs",
          },
          {
            level: 'error',
            text: 'Error apply-discounts: the custom code file this step names does not exist',
          },
        ]);
        const marks = await page.evaluate<
          { node: string | null; text: string }[]
        >(
          `[...document.querySelectorAll('.pipeline-graph .finding-mark')].map((mark) => ({
            node: mark.closest('.react-flow__node')?.getAttribute('data-id') ?? null,
            text: mark.textContent,
          }))`,
        );
        expect(marks).toEqual([
          { node: 'step:apply-discounts', text: '2 errors' },
        ]);
        await waitFor(
          page,
          clickWhenReady(
            `document.querySelector('.deploy-findings button[aria-label="Select Custom code apply-discounts on the graph"]')`,
          ),
          'the finding’s block button',
          appearTimeout,
        );
        await waitFor(
          page,
          `document.querySelector('.react-flow__node.selected')?.getAttribute('data-id') === 'step:apply-discounts'`,
          'the block selected on the graph',
          appearTimeout,
        );
        const said = await page.evaluate<string>(
          `document.querySelector('.selection')?.textContent ?? ''`,
        );
        expect(said).toBe('Selected: Custom code apply-discounts');
        await expectGraphDrawn(page, '.pipeline-graph', 6);
      },
      caseTimeout,
    );

    it(
      'draws an imported pipeline',
      async () => {
        const page = chrome!;
        await page.navigate(dev!.openUrl);
        await waitFor(
          page,
          clickWhenReady(
            `[...document.querySelectorAll('.import-offer')].find((o) => o.textContent.includes('orders'))?.querySelector('button')`,
          ),
          'the Import button of "orders"',
          appearTimeout,
        );
        await waitFor(
          page,
          clickWhenReady(`document.querySelector('.import-candidate input')`),
          'the import candidate',
          appearTimeout,
        );
        await waitFor(
          page,
          clickWhenReady(`document.querySelector('.import-submit')`),
          'the import confirmation',
          appearTimeout,
        );
        await waitFor(
          page,
          `!!document.querySelector('.imported-graph')`,
          'the imported graph',
          appearTimeout,
        );
        await expectGraphDrawn(page, '.pipeline-graph.imported-graph', 4);
        // Selecting the Kafka destination fills the topic input above the
        // graph (#97), and the graph is still drawn whole below the
        // controls. No edit is sent.
        await waitFor(
          page,
          clickWhenReady(
            `document.querySelector('.imported-graph .react-flow__node[data-id^="mapped:kafkaDestination-1:"]')`,
          ),
          'the Kafka destination node',
          appearTimeout,
        );
        await waitFor(
          page,
          `document.querySelector('.import-block input')?.value === 'billing'`,
          'the topic input holding the destination topic',
          appearTimeout,
        );
        await expectGraphDrawn(page, '.pipeline-graph.imported-graph', 4);
      },
      caseTimeout,
    );

    it(
      'keeps the page as high as a small window, and scrolls the side panel',
      async () => {
        const page = chrome!;
        await page.resize(1024, 500);
        await page.navigate(dev!.openUrl);
        await waitFor(
          page,
          `document.querySelectorAll('.side-panel .picker-root .visually-hidden').length === 2`,
          'the authorized directory in the side panel',
          appearTimeout,
        );
        const measured = await page.evaluate<Measurement>(measureSidePanel);
        expect(measured.problems, JSON.stringify(measured)).toEqual([]);
      },
      caseTimeout,
    );
  },
);
