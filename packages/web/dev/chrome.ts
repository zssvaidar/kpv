// A headless Chrome for a test that must see what a browser draws, driven over
// the DevTools protocol with Node's own WebSocket, so no browser driver is a
// dependency (CLAUDE.md, Development).
//
// Chrome picks its own debugging port and says which on stderr; the page
// target is then found through that port's HTTP listing. Nothing here writes
// a page URL into an error or a log, because the URL a test opens carries the
// session token.

import { spawn, spawnSync } from 'node:child_process';

/** The first Chrome on PATH, by the names it is installed under, or null. */
export function findChrome(): string | null {
  for (const name of ['google-chrome', 'google-chrome-stable', 'chromium']) {
    const found = spawnSync('which', [name], { encoding: 'utf8' });
    const path = found.stdout?.trim();
    if (found.status === 0 && path) return path;
  }
  return null;
}

/** The one page of a running Chrome. */
export interface ChromePage {
  /** Loads a URL and waits for the protocol to answer. */
  navigate(url: string): Promise<void>;
  /**
   * Evaluates an expression in the page, awaiting it if it is a promise, and
   * returns its value. Rejects if the page throws or the protocol refuses.
   */
  evaluate<T>(expression: string): Promise<T>;
  /**
   * Evaluates an expression every 100 ms until its value is truthy and
   * returns that value. A throw counts as not yet. On timeout the error names
   * `what` and carries the last value or error.
   */
  waitFor<T>(expression: string, what: string, timeoutMs: number): Promise<T>;
  /** Gives the page a viewport of this size, in CSS pixels, until the next call. */
  resize(width: number, height: number): Promise<void>;
  /** Closes the connection and stops Chrome, settling once it has exited. */
  stop(): Promise<void>;
}

interface ProtocolMessage {
  id?: number;
  result?: {
    result?: { value?: unknown };
    exceptionDetails?: {
      text?: string;
      exception?: { description?: string };
    };
  };
  error?: { message?: string };
}

/**
 * Starts a headless Chrome with its own profile and connects to its page.
 * Rejects if Chrome exits before it says where it listens.
 */
export async function startChrome(
  binary: string,
  profileDir: string,
): Promise<ChromePage> {
  const child = spawn(
    binary,
    [
      '--headless=new',
      '--no-first-run',
      '--disable-gpu',
      '--window-size=1600,1000',
      '--remote-debugging-port=0',
      `--user-data-dir=${profileDir}`,
      'about:blank',
    ],
    { stdio: ['ignore', 'ignore', 'pipe'] },
  );
  const exited = new Promise<void>((resolve) => {
    if (child.exitCode !== null || child.signalCode !== null) resolve();
    else child.once('exit', () => resolve());
  });
  const stopChild = async () => {
    if (child.exitCode === null && child.signalCode === null) {
      child.kill('SIGTERM');
    }
    await exited;
  };

  let socket: WebSocket;
  try {
    const listening = await new Promise<string>((resolve, reject) => {
      let stderr = '';
      child.stderr.setEncoding('utf8');
      child.stderr.on('data', (chunk: string) => {
        stderr += chunk;
        const match = /DevTools listening on (ws:\/\/\S+)/.exec(stderr);
        if (match?.[1] !== undefined) resolve(match[1]);
      });
      child.once('error', reject);
      child.once('exit', (code, signal) =>
        reject(
          new Error(
            `Chrome exited (${code ?? signal}) before it was ready:\n${stderr}`,
          ),
        ),
      );
    });
    const listing = (await (
      await fetch(`http://${new URL(listening).host}/json/list`)
    ).json()) as { type: string; webSocketDebuggerUrl: string }[];
    const target = listing.find((entry) => entry.type === 'page');
    if (target === undefined) throw new Error('Chrome has no page target');
    socket = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise<void>((resolve, reject) => {
      socket.onopen = () => resolve();
      socket.onerror = () =>
        reject(new Error('the DevTools connection failed'));
    });
  } catch (err) {
    await stopChild();
    throw err;
  }

  let nextId = 0;
  let closed = false;
  const pending = new Map<
    number,
    { resolve: (m: ProtocolMessage) => void; reject: (e: Error) => void }
  >();
  socket.onmessage = (event) => {
    const message = JSON.parse(String(event.data)) as ProtocolMessage;
    if (message.id === undefined) return;
    pending.get(message.id)?.resolve(message);
    pending.delete(message.id);
  };
  socket.onclose = () => {
    closed = true;
    for (const call of pending.values()) {
      call.reject(new Error('the DevTools connection closed'));
    }
    pending.clear();
  };

  const send = (
    method: string,
    params: Record<string, unknown> = {},
  ): Promise<ProtocolMessage> => {
    if (closed) {
      return Promise.reject(new Error('the DevTools connection closed'));
    }
    const id = ++nextId;
    return new Promise<ProtocolMessage>((resolve, reject) => {
      pending.set(id, { resolve, reject });
      socket.send(JSON.stringify({ id, method, params }));
    }).then((message) => {
      if (message.error !== undefined) {
        // The protocol's message names the method, never the parameters.
        throw new Error(
          `${method} failed: ${message.error.message ?? 'no message'}`,
        );
      }
      return message;
    });
  };

  const evaluate = async <T>(expression: string): Promise<T> => {
    const message = await send('Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
    });
    const thrown = message.result?.exceptionDetails;
    if (thrown !== undefined) {
      throw new Error(
        `the page threw: ${thrown.exception?.description ?? thrown.text ?? 'no description'}`,
      );
    }
    return message.result?.result?.value as T;
  };

  return {
    navigate: async (url) => {
      await send('Page.navigate', { url });
    },
    evaluate,
    waitFor: async <T>(expression: string, what: string, timeoutMs: number) => {
      const deadline = Date.now() + timeoutMs;
      let last: unknown;
      for (;;) {
        try {
          last = await evaluate<T>(expression);
          if (last) return last as T;
        } catch (err) {
          if (closed) throw err;
          last = err instanceof Error ? err.message : err;
        }
        if (Date.now() >= deadline) {
          throw new Error(
            `timed out after ${timeoutMs} ms waiting for ${what}; last: ${JSON.stringify(last)}`,
          );
        }
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
    },
    resize: async (width, height) => {
      await send('Emulation.setDeviceMetricsOverride', {
        width,
        height,
        deviceScaleFactor: 1,
        mobile: false,
      });
    },
    stop: async () => {
      socket.close();
      await stopChild();
    },
  };
}
