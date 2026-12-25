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
// The agent gets a scratch HOME and XDG_CONFIG_HOME, as in import.test.ts,
// and the project, Vite's cache and Chrome's profile are inside that home too.
// Without Chrome the cases are skipped, except under CI, where they fail.

import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, it } from 'vitest';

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
 * from its URL.
 */
async function loadOnce(page: ChromePage, url: string): Promise<void> {
  let last = '';
  for (let attempt = 1; attempt <= loadAttempts; attempt++) {
    try {
      await page.navigate(url);
      await page.waitFor(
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

let home: string | null = null;
let dev: DevSetup | null = null;
let chrome: ChromePage | null = null;

describe.skipIf(chromeBinary === null && !inCI)(
  'the pipeline graph in Chrome',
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

      dev = await startDev({
        port: 0,
        agentLog: () => undefined,
        environment: {
          PATH: process.env['PATH'] ?? '',
          HOME: home,
          XDG_CONFIG_HOME: join(home, '.config'),
        },
        cacheDir: join(home, 'vite'),
      });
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
        await page.waitFor(
          clickWhenReady(buttonNamed('Open')),
          'the Open button',
          appearTimeout,
        );
        await page.waitFor(
          `!!document.querySelector('.pipeline-graph')`,
          'the opened graph',
          appearTimeout,
        );
        await expectGraphDrawn(page, '.pipeline-graph', 6);
      },
      caseTimeout,
    );

    it(
      'draws an imported pipeline',
      async () => {
        const page = chrome!;
        await page.navigate(dev!.openUrl);
        await page.waitFor(
          clickWhenReady(
            `[...document.querySelectorAll('.import-offer')].find((o) => o.textContent.includes('orders'))?.querySelector('button')`,
          ),
          'the Import button of "orders"',
          appearTimeout,
        );
        await page.waitFor(
          clickWhenReady(`document.querySelector('.import-candidate input')`),
          'the import candidate',
          appearTimeout,
        );
        await page.waitFor(
          clickWhenReady(`document.querySelector('.import-submit')`),
          'the import confirmation',
          appearTimeout,
        );
        await page.waitFor(
          `!!document.querySelector('.imported-graph')`,
          'the imported graph',
          appearTimeout,
        );
        await expectGraphDrawn(page, '.pipeline-graph.imported-graph', 4);
      },
      caseTimeout,
    );
  },
);
