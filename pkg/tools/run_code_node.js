const { createRequire } = require('node:module');
const { createInterface } = require('node:readline');
const { Readable } = require('node:stream');
const { inspect } = require('node:util');
const { join } = require('node:path');
const http = require('node:http');

const workspaceRequire = createRequire(join(process.cwd(), 'alice.js'));
const fs = require('node:fs/promises');
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor;
const endpoint = process.env.PICOCLAW_TOOL_URL;
const authorization = `Bearer ${process.env.PICOCLAW_TOOL_TOKEN}`;
let connection;

function request(name, args, stream) {
  return new Promise((resolve, reject) => {
    const body = JSON.stringify({ name, args, stream });
    const req = http.request(`${endpoint}/call`, {
      method: 'POST',
      headers: { authorization, 'content-type': 'application/json', 'content-length': Buffer.byteLength(body) },
    }, resolve);
    req.on('error', reject);
    req.end(body);
  });
}

async function raw(name, args) {
  const response = await request(name, args, false);
  const { ok, output } = await new Response(Readable.toWeb(response)).json();
  if (!ok) return { ok: false, error: output };
  try { return { ok: true, value: JSON.parse(output) }; }
  catch { return { ok: true, value: output }; }
}

async function* events(args) {
  const response = await request('events', args, true);
  if (response.statusCode !== 200) {
    const result = await new Response(Readable.toWeb(response)).json();
    throw new Error(`events: ${result.output}`);
  }
  const lines = createInterface({ input: response, crlfDelay: Infinity });
  try {
    for await (const line of lines) {
      if (line) yield JSON.parse(line);
    }
    if (response.trailers['x-alice-stream-error']) {
      throw new Error(response.trailers['x-alice-stream-error']);
    }
  } finally {
    lines.close();
    response.destroy();
  }
}

const tools = new Proxy(Object.freeze({ events }), {
  get(target, name) {
    if (name in target || typeof name !== 'string' || name === 'then') return target[name];
    return async (args = {}) => {
      if (name === 'show' && (Buffer.isBuffer(args) || args instanceof Uint8Array)) {
        args = { image_base64: Buffer.from(args).toString('base64') };
      }
      const result = await raw(name, args);
      if (!result.ok) throw new Error(`${name}: ${result.error}`);
      return result.value;
    };
  },
});

async function browser() {
  const cdp = process.env.ALICE_CHROMIUM_CDP;
  if (!cdp) throw new Error('the gateway has no Chromium browser configured');
  if (!connection) {
    const modulePath = process.env.ALICE_PLAYWRIGHT_MODULE || 'playwright-core';
    connection = workspaceRequire(modulePath).chromium.connectOverCDP(cdp);
  }
  return connection;
}

async function page() {
  const context = (await browser()).contexts()[0];
  return context.pages()[0] || context.newPage();
}

const alice = Object.freeze({ raw, browser, page, snapshot: async (target) => (target || await page()).locator('body').ariaSnapshot() });
const programConsole = new console.Console(process.stderr, process.stderr);

async function run(code) {
  try {
    const program = new AsyncFunction('tools', 'alice', 'fs', 'require', 'console', code);
    const value = await program(tools, alice, fs, workspaceRequire, programConsole);
    if (value !== undefined) {
      let output;
      try { output = typeof value === 'string' ? value : JSON.stringify(value); }
      catch { output = inspect(value, { depth: 4 }); }
      if (output !== undefined) process.stdout.write(output);
    }
  } catch (error) {
    programConsole.error(error);
    process.exitCode = 1;
  } finally {
    if (connection) await connection.then((client) => client.close()).catch(() => {});
  }
}
