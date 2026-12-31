// The ingress at the Worker boundary, in the Workers runtime. devrelay's
// tests check the same cases in Go
// (internal/relay/devrelay/ingress_test.go, internal/relay/connector/
// ingress_test.go), and both read the limits, paths and header fields from
// internal/relay/testdata.

import { env as bindings, evictDurableObject, runDurableObjectAlarm, runInDurableObject, SELF } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import { standingClock } from "./clock";
import type { Env, Ingress } from "../src/index";
import {
  type Field,
  forwardRequest,
  forwardResponse,
  HTTP_BODY,
  HTTP_END,
  HTTP_HEAD,
  HTTP_RESET,
  httpFrame,
  INGRESS_HEAD_TIMEOUT_MS,
  INGRESS_MAX_BACKLOG,
  INGRESS_MAX_BODY,
  INGRESS_MAX_HEAD,
  INGRESS_MAX_IN_FLIGHT,
  INGRESS_MAX_REQUEST_MS,
  INGRESS_PER_ADDRESS,
  INGRESS_PER_ID,
  INGRESS_SANDBOX,
  ingressPath,
  RECONNECTING_PAGE,
  MAX_HTTP_CHUNK,
  MAX_SOCKET_AGE_MS,
  parseHTTP,
  roomOf,
} from "../src/protocol";
import fieldCases from "../../internal/relay/testdata/ingress-headers.json";
import limits from "../../internal/relay/testdata/ingress-limits.json";
import pathCases from "../../internal/relay/testdata/ingress-paths.json";

const env = bindings as unknown as Env;
const base = "https://relay.test";

function newSecret(): string {
  const b = crypto.getRandomValues(new Uint8Array(32));
  return btoa(String.fromCharCode(...b)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

let lastAddress = 0;
const nextAddress = () => `198.51.100.${++lastAddress}`;

type Frame = { id: Uint8Array; op: number; payload: Uint8Array };

// Mac is a synthetic Mac on its ingress socket.
class Mac {
  private frames: Frame[] = [];
  private closes: { code: number; reason: string }[] = [];
  private wake: (() => void) | null = null;

  constructor(readonly ws: WebSocket) {
    ws.binaryType = "arraybuffer";
    ws.accept();
    ws.addEventListener("message", (e) => {
      const b = new Uint8Array(e.data as ArrayBuffer);
      const f = parseHTTP(b);
      if (f === null) throw new Error("a bad frame from the relay");
      this.frames.push({ id: b.slice(2, 18), op: f.op, payload: f.payload.slice() });
      this.wake?.();
    });
    ws.addEventListener("close", (e) => {
      this.closes.push({ code: e.code, reason: e.reason });
      this.wake?.();
    });
  }

  private async wait(ready: () => boolean): Promise<void> {
    const deadline = Date.now() + 5000;
    while (!ready()) {
      if (Date.now() > deadline) throw new Error("no event");
      await new Promise<void>((resolve) => {
        this.wake = resolve;
        setTimeout(resolve, 20);
      });
    }
  }

  async frame(): Promise<Frame> {
    await this.wait(() => this.frames.length > 0);
    return this.frames.shift()!;
  }

  async closed(): Promise<{ code: number; reason: string }> {
    await this.wait(() => this.closes.length > 0);
    return this.closes[0];
  }

  // request reads one whole request: its head and its body.
  async request(): Promise<{ id: Uint8Array; head: { method: string; host: string; path: string; headers: Field[] }; body: Uint8Array; frames: number }> {
    const h = await this.frame();
    expect(h.op).toBe(HTTP_HEAD);
    const parts: Uint8Array[] = [];
    let frames = 1;
    for (;;) {
      const f = await this.frame();
      frames++;
      expect(f.id).toEqual(h.id);
      if (f.op === HTTP_END) break;
      expect(f.op).toBe(HTTP_BODY);
      parts.push(f.payload);
    }
    const body = new Uint8Array(parts.reduce((n, p) => n + p.byteLength, 0));
    let at = 0;
    for (const p of parts) {
      body.set(p, at);
      at += p.byteLength;
    }
    return { id: h.id, head: JSON.parse(new TextDecoder().decode(h.payload)), body, frames };
  }

  answer(id: Uint8Array, status: number, headers: Field[], ...body: Uint8Array[]): void {
    this.ws.send(httpFrame(id, HTTP_HEAD, new TextEncoder().encode(JSON.stringify({ status, headers }))));
    for (const b of body) {
      for (let i = 0; i < b.byteLength; i += MAX_HTTP_CHUNK) this.ws.send(httpFrame(id, HTTP_BODY, b.subarray(i, i + MAX_HTTP_CHUNK)));
    }
    this.ws.send(httpFrame(id, HTTP_END));
  }
}

async function ingress(address = nextAddress()) {
  const secret = newSecret();
  const id = (await roomOf(secret))!;
  return {
    id,
    secret,
    url: `${base}/o/${id}`,
    mac: async () => {
      const resp = await SELF.fetch(`${base}/v1/ingress/${id}`, { headers: { Upgrade: "websocket", Authorization: `Bearer ${secret}`, "CF-Connecting-IP": address } });
      expect(resp.status).toBe(101);
      return new Mac(resp.webSocket!);
    },
    stub: () => env.INGRESS.get(env.INGRESS.idFromName(id)),
  };
}

const text = (s: string) => new TextEncoder().encode(s);

async function waitFor<T>(f: () => Promise<T | null>): Promise<T> {
  const deadline = Date.now() + 3000;
  for (;;) {
    const v = await f();
    if (v !== null) return v;
    if (Date.now() > deadline) throw new Error("not in time");
    await new Promise((r) => setTimeout(r, 20));
  }
}

describe("the ingress", () => {
  it("uses the limits, paths and header fields devrelay uses", () => {
    expect({
      maxBody: INGRESS_MAX_BODY,
      maxHead: INGRESS_MAX_HEAD,
      maxInFlight: INGRESS_MAX_IN_FLIGHT,
      requestsPerMinutePerID: INGRESS_PER_ID,
      requestsPerMinutePerAddress: INGRESS_PER_ADDRESS,
      headTimeoutSeconds: INGRESS_HEAD_TIMEOUT_MS / 1000,
      maxRequestSeconds: INGRESS_MAX_REQUEST_MS / 1000,
      maxBacklog: INGRESS_MAX_BACKLOG,
    }).toEqual({ ...limits, comment: undefined });
    for (const c of pathCases.cases) {
      expect(ingressPath(c.path), c.path).toEqual(c.id === null ? null : { id: c.id, forward: c.forward });
    }
    for (const c of fieldCases.request) expect(forwardRequest(c.in as Field[])).toEqual(c.out);
    for (const c of fieldCases.response) expect(forwardResponse(c.in as Field[])).toEqual(c.out);
  });

  it("admits a Mac's socket only with its secret", async () => {
    const r = await ingress();
    const refused = async (init: RequestInit, path = `/v1/ingress/${r.id}`) => {
      const resp = await SELF.fetch(base + path, init);
      return [resp.status, (await resp.text()).trim()];
    };
    expect(await refused({ method: "POST" })).toEqual([405, "method not allowed"]);
    expect(await refused({ headers: { Authorization: `Bearer ${r.secret}` } })).toEqual([426, "WebSocket upgrade required"]);
    expect(await refused({ headers: { Upgrade: "websocket" } })).toEqual([401, "ingress secret refused"]);
    expect(await refused({ headers: { Upgrade: "websocket", Authorization: `Bearer ${newSecret()}` } })).toEqual([401, "ingress secret refused"]);
    // A second socket replaces the first.
    const first = await r.mac();
    const second = await r.mac();
    expect((await first.closed()).code).toBe(1008);
    // A frame of another kind closes the Mac's socket.
    second.ws.send(new Uint8Array(18).fill(1));
    expect(await second.closed()).toEqual({ code: 1008, reason: "bad ingress frame" });
  });

  it("refuses with 503 while the Mac is away", async () => {
    const r = await ingress();
    const resp = await SELF.fetch(`${r.url}/mcp`, { method: "POST", body: "{}" });
    expect([resp.status, (await resp.text()).trim()]).toEqual([503, "the computer is not connected"]);
  });

  it("answers the consent page with a page that reloads while the Mac is away", async () => {
    const r = await ingress();
    const resp = await SELF.fetch(`${r.url}/authorize?request=cr_x`);
    expect(resp.status).toBe(503);
    expect(resp.headers.get("Content-Type")).toBe("text/html; charset=utf-8");
    expect(resp.headers.get("Content-Security-Policy")).toBe(INGRESS_SANDBOX);
    expect(await resp.text()).toBe(RECONNECTING_PAGE);
    const post = await SELF.fetch(`${r.url}/authorize`, { method: "POST" });
    expect([post.status, (await post.text()).trim()]).toEqual([503, "the computer is not connected"]);
  });

  it("forwards a request and its answer", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const pending = SELF.fetch(`${r.url}/mcp?x=1`, {
      method: "POST",
      body: '{"jsonrpc":"2.0"}',
      headers: { "Content-Type": "application/json", Cookie: "a=b", "Mcp-Method": "tools/list" },
    });
    const req = await mac.request();
    expect(req.head).toEqual({
      method: "POST",
      host: "relay.test",
      path: "/mcp?x=1",
      headers: [["content-type", "application/json"], ["mcp-method", "tools/list"]],
    });
    expect(new TextDecoder().decode(req.body)).toBe('{"jsonrpc":"2.0"}');
    mac.answer(req.id, 201, [["Content-Type", "application/json"], ["Set-Cookie", "x=y"]], text('{"ok":true}'));
    const resp = await pending;
    expect(resp.status).toBe(201);
    expect(await resp.text()).toBe('{"ok":true}');
    expect(resp.headers.get("Set-Cookie")).toBeNull();
    expect(resp.headers.get("Content-Security-Policy")).toBe(INGRESS_SANDBOX);
    // The well-known form of the resource under the prefix.
    const wk = SELF.fetch(`${base}/.well-known/oauth-protected-resource/o/${r.id}/mcp`);
    const got = await mac.request();
    expect(got.head.path).toBe("/.well-known/oauth-protected-resource/mcp");
    mac.answer(got.id, 404, []);
    expect((await wk).status).toBe(404);
  });

  it("carries bodies over one frame in fragments", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const big = new Uint8Array(200 << 10);
    for (let i = 0; i < big.byteLength; i += 65536) crypto.getRandomValues(big.subarray(i, i + 65536));
    const pending = SELF.fetch(`${r.url}/mcp`, { method: "POST", body: big });
    const req = await mac.request();
    expect(req.body).toEqual(big);
    expect(req.frames).toBe(2 + Math.ceil(big.byteLength / MAX_HTTP_CHUNK));
    mac.answer(req.id, 200, [], big);
    expect(new Uint8Array(await (await pending).arrayBuffer())).toEqual(big);
    const over = await SELF.fetch(`${r.url}/mcp`, { method: "POST", body: new Uint8Array(INGRESS_MAX_BODY + 1) });
    expect([over.status, (await over.text()).trim()]).toEqual([413, "request body too large"]);
    // A body of no stated length: the limit holds while it is read.
    const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
    const w = writable.getWriter();
    const unsized = SELF.fetch(`${r.url}/mcp`, { method: "POST", body: readable });
    for (let i = 0; i <= INGRESS_MAX_BODY / 65536; i++) w.write(new Uint8Array(65536)).catch(() => {});
    const resp = await unsized;
    expect([resp.status, (await resp.text()).trim()]).toEqual([413, "request body too large"]);
    w.abort().catch(() => {});
    const head = await SELF.fetch(`${r.url}/mcp`, { headers: { "X-Big": "a".repeat(INGRESS_MAX_HEAD) } });
    expect([head.status, (await head.text()).trim()]).toEqual([431, "request header fields too large"]);
  });

  it("streams an answer while it is open", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const pending = SELF.fetch(`${r.url}/mcp`, { headers: { Accept: "text/event-stream" } });
    const req = await mac.request();
    mac.ws.send(httpFrame(req.id, HTTP_HEAD, text(JSON.stringify({ status: 200, headers: [["content-type", "text/event-stream"]] }))));
    const resp = await pending;
    expect(resp.headers.get("Content-Type")).toBe("text/event-stream");
    const reader = resp.body!.getReader();
    for (const e of ["one", "two"]) {
      mac.ws.send(httpFrame(req.id, HTTP_BODY, text(`data: ${e}\n\n`)));
      expect(new TextDecoder().decode((await reader.read()).value)).toBe(`data: ${e}\n\n`);
    }
    mac.ws.send(httpFrame(req.id, HTTP_END));
    expect((await reader.read()).done).toBe(true);
  });

  it("fails a request the Mac resets or leaves, or does not answer in time", async () => {
    const r = await ingress();
    let mac = await r.mac();
    let pending = SELF.fetch(`${r.url}/mcp`, { method: "POST" });
    let req = await mac.request();
    mac.ws.send(httpFrame(req.id, HTTP_RESET));
    let resp = await pending;
    expect([resp.status, (await resp.text()).trim()]).toEqual([502, "the computer failed the request"]);
    // No head in time (INGRESS_TIMEOUTS_MS in vitest.config.ts): 504, and
    // the Mac is stalled: its socket closes, with what is queued for it.
    pending = SELF.fetch(`${r.url}/mcp`, { method: "POST" });
    req = await mac.request();
    resp = await pending;
    expect([resp.status, (await resp.text()).trim()]).toEqual([504, "the computer did not answer in time"]);
    expect(await mac.closed()).toEqual({ code: 1008, reason: "the computer did not answer in time" });
    // A Mac that leaves fails its requests.
    mac = await r.mac();
    pending = SELF.fetch(`${r.url}/mcp`, { method: "POST" });
    await mac.request();
    mac.ws.close(1000, "");
    resp = await pending;
    expect([resp.status, (await resp.text()).trim()]).toEqual([502, "the computer's connection ended"]);
    // After hibernation the socket still takes requests.
    mac = await r.mac();
    await evictDurableObject(r.stub());
    pending = SELF.fetch(`${r.url}/mcp`);
    req = await mac.request();
    mac.answer(req.id, 204, []);
    expect((await pending).status).toBe(204);
  }, 20_000);

  it("holds a slot while a body is read, and refuses a slow one", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const uploads = [];
    const writers = [];
    for (let i = 0; i < INGRESS_MAX_IN_FLIGHT; i++) {
      const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
      const w = writable.getWriter();
      w.write(new Uint8Array(1024));
      writers.push(w);
      uploads.push(SELF.fetch(`${r.url}/mcp`, { method: "POST", body: readable }));
    }
    // Every upload holds its slot (a probe that reached the Mac would
    // stall it).
    await waitFor(() => runInDurableObject(r.stub(), async (o: Ingress) => ((o as unknown as { exchanges: Map<string, unknown> }).exchanges.size === INGRESS_MAX_IN_FLIGHT ? true : null)));
    const over = await SELF.fetch(`${r.url}/mcp`);
    expect([over.status, (await over.text()).trim()]).toEqual([503, "too many requests in flight"]);
    for (const u of uploads) expect([(await u).status, (await (await u).text()).trim()]).toEqual([408, "request body too slow"]);
    for (const w of writers) w.abort().catch(() => {});
    // Nothing reached the Mac, and the slots are free again.
    const pending = SELF.fetch(`${r.url}/mcp`);
    const req = await mac.request();
    expect(req.head.path).toBe("/mcp");
    mac.answer(req.id, 204, []);
    expect((await pending).status).toBe(204);
  }, 20_000);

  // The client leaves after its head and 4 bytes: the body stream errors
  // inside the object, as a dropped connection does at the edge.
  it("frees the slots of uploads whose body read fails", async () => {
    const r = await ingress();
    const mac = await r.mac();
    for (let i = 0; i < INGRESS_MAX_IN_FLIGHT + 1; i++) {
      const status = await runInDurableObject(r.stub(), async (o: Ingress) => {
        const body = new ReadableStream<Uint8Array>({
          start(c) {
            c.enqueue(new Uint8Array(4));
            setTimeout(() => c.error(new Error("the client left")), 10);
          },
        });
        const resp = await o.fetch(new Request(`${r.url}/mcp`, { method: "POST", body }));
        return [resp.status, (await resp.text()).trim(), (o as unknown as { exchanges: Map<string, unknown> }).exchanges.size];
      });
      expect(status).toEqual([400, "the request body could not be read", 0]);
    }
    const pending = SELF.fetch(`${r.url}/mcp`);
    const req = await mac.request();
    mac.answer(req.id, 204, []);
    expect((await pending).status).toBe(204);
  });

  // The lifetime is 6 s (vitest.config.ts).
  it("ends a request at its admission and lifetime", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const started = Date.now();
    const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
    const w = writable.getWriter();
    const pending = SELF.fetch(`${r.url}/mcp`, { method: "POST", body: readable });
    w.write(text("{"));
    await new Promise((resolve) => setTimeout(resolve, 2000));
    w.write(text("}"));
    w.close();
    const req = await mac.request();
    mac.ws.send(httpFrame(req.id, HTTP_HEAD, text(JSON.stringify({ status: 200, headers: [["content-type", "text/event-stream"]] }))));
    const resp = await pending;
    await expect(resp.text()).rejects.toThrow();
    const took = Date.now() - started;
    expect(took).toBeGreaterThan(5500);
    expect(took).toBeLessThan(7500);
    const reset = await mac.frame();
    expect([reset.id, reset.op]).toEqual([req.id, HTTP_RESET]);
  }, 20_000);

  it("closes a Mac that does not take its requests", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const results = [];
    for (let i = 0; i < INGRESS_MAX_IN_FLIGHT + 1; i++) {
      const resp = await SELF.fetch(`${r.url}/mcp`, { method: "POST", body: new Uint8Array(64 << 10) });
      results.push(resp.status);
      await resp.arrayBuffer();
    }
    expect(results[0]).toBe(504);
    expect(results.slice(1).every((s) => s === 503)).toBe(true);
    expect(await mac.closed()).toEqual({ code: 1008, reason: "the computer did not answer in time" });
  }, 20_000);

  it("bounds the requests in flight", async () => {
    const r = await ingress();
    const mac = await r.mac();
    const address = nextAddress();
    const held = [];
    for (let i = 0; i < INGRESS_MAX_IN_FLIGHT; i++) held.push(SELF.fetch(`${r.url}/mcp`, { headers: { "CF-Connecting-IP": address } }));
    const ids = [];
    for (let i = 0; i < INGRESS_MAX_IN_FLIGHT; i++) ids.push((await mac.request()).id);
    const over = await SELF.fetch(`${r.url}/mcp`, { headers: { "CF-Connecting-IP": address } });
    expect([over.status, (await over.text()).trim(), over.headers.get("Retry-After")]).toEqual([503, "too many requests in flight", "5"]);
    for (const id of ids) mac.answer(id, 204, []);
    for (const h of held) expect((await h).status).toBe(204);
  });

  // The limits by time run on a clock that stands (standingClock): on the
  // real one a machine slower than the refill never reaches them. A new
  // address costs a new object with its own storage, about 100 ms, so the
  // requests come from few addresses.
  const send = (url: string, n: number, address: (i: number) => string) =>
    Promise.all(
      Array.from({ length: n }, async (_, i) => {
        const resp = await SELF.fetch(`${url}/mcp`, { headers: { "CF-Connecting-IP": address(i) } });
        return { status: resp.status, text: (await resp.text()).trim(), retry: resp.headers.get("Retry-After") };
      }),
    );

  it("bounds the requests per client address", async () => {
    const clock = standingClock();
    const r = await ingress();
    const address = nextAddress();
    const refused = { status: 429, text: "too many requests from this address", retry: "60" };
    const got = await send(r.url, INGRESS_PER_ADDRESS + 5, () => address);
    expect(got.filter((g) => g.status === 429)).toEqual(Array(5).fill(refused));
    // The count is the address's, whichever ingress it asks.
    expect(await send((await ingress()).url, 1, () => address)).toEqual([refused]);
    // It refills over a minute, and another address is not limited.
    clock.pass(60_000 / INGRESS_PER_ADDRESS);
    expect((await send(r.url, 2, () => address)).filter((g) => g.status === 429)).toEqual([refused]);
    expect((await send(r.url, 1, nextAddress))[0].status).not.toBe(429);
  }, 30_000);

  it("bounds the requests per ingress id", async () => {
    const clock = standingClock();
    const r = await ingress();
    // Few enough requests of each address for its own limit.
    const addresses = Array.from({ length: Math.ceil(INGRESS_PER_ID / INGRESS_PER_ADDRESS) + 1 }, nextAddress);
    const spread = (i: number) => addresses[i % addresses.length];
    const refused = { status: 429, text: "too many requests for this computer", retry: "60" };
    const got = await send(r.url, INGRESS_PER_ID + 5, spread);
    expect(got.filter((g) => g.status === 429)).toEqual(Array(5).fill(refused));
    clock.pass(60_000 / INGRESS_PER_ID);
    expect((await send(r.url, 2, spread)).filter((g) => g.status === 429)).toEqual([refused]);
  }, 30_000);

  it("closes the Mac's socket at its age by its alarm", async () => {
    const r = await ingress();
    const mac = await r.mac();
    // Too early: the alarm sets itself again, and the socket stays.
    expect(await runDurableObjectAlarm(r.stub())).toBe(true);
    const pending = SELF.fetch(`${r.url}/mcp`);
    const req = await mac.request();
    mac.answer(req.id, 204, []);
    expect((await pending).status).toBe(204);
    await runInDurableObject(r.stub(), async (_: Ingress, state) => {
      expect(await state.storage.getAlarm()).toBeGreaterThan(Date.now() + MAX_SOCKET_AGE_MS - 60_000);
      for (const ws of state.getWebSockets("mac")) ws.serializeAttachment({ ...ws.deserializeAttachment(), opened: Date.now() - MAX_SOCKET_AGE_MS });
    });
    expect(await runDurableObjectAlarm(r.stub())).toBe(true);
    expect(await mac.closed()).toEqual({ code: 1000, reason: "socket age limit" });
  });
});
