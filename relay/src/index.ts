// The Cloudflare relay. The Worker admits
// a request and routes it to one Durable Object per room or per Mac
// ingress. A room pairs its host's one socket with player sockets and
// forwards opaque frames, reading only their header. It speaks the protocol
// of the local relay internal/relay/devrelay.
//
// Cost guards: a room accepts sockets with the hibernation API only and
// keeps all routing state in socket tags and attachments. It sets one alarm
// (its host socket's age), opens no outbound socket, stores no key, retries
// nothing and forwards one frame per event. Only the Address object, one per
// client address, stores a few rows and sets one alarm.

import { DurableObject } from "cloudflare:workers";
import {
  addressKey,
  CONSENT_PATH,
  type Bucket,
  endFrame,
  header,
  hex,
  type Field,
  forwardRequest,
  forwardResponse,
  HOST_BURST,
  HOST_RATE,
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
  INGRESS_SOCKET_PATH,
  ingressPath,
  MAX_HTTP_CHUNK,
  parseHTTP,
  KIND_CLIENT_HELLO,
  KIND_DATA,
  KIND_END,
  KIND_MAC_HELLO,
  KIND_REJECT,
  MAX_FRAME,
  MAX_SOCKET_AGE_MS,
  OPENS_PER_MINUTE,
  PLAYER_BURST,
  PLAYER_RATE,
  ROOM_MAX_PLAYERS,
  ROOM_PATH,
  RECONNECTING_PAGE,
  roomOf,
  ROOMS_PER_ADDRESS,
  spend,
} from "./protocol";

export interface Env {
  // Table rooms: one object per room, and one per client address that
  // counts its room opens.
  ROOM: DurableObjectNamespace<Room>;
  ADDRESS: DurableObjectNamespace<Address>;
  // The ingress: one object per ingress id.
  INGRESS: DurableObjectNamespace<Ingress>;
  // Tests only: "head,request" timeouts of the ingress in ms.
  INGRESS_TIMEOUTS_MS?: string;
}

function refuse(status: number, message: string, headers?: Record<string, string>): Response {
  return new Response(message + "\n", { status, headers: { "Content-Type": "text/plain", ...headers } });
}

// away is the answer to a public request while the Mac's ingress socket
// is away: the consent page's GET gets a page that reloads itself,
// any other request the plain refusal.
function away(page: boolean, status = 503, message = "the computer is not connected"): Response {
  if (!page) return refuse(status, message);
  return new Response(RECONNECTING_PAGE, {
    status: 503,
    headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store", "Retry-After": "2", "Content-Security-Policy": INGRESS_SANDBOX },
  });
}

// The Worker: every refusal that needs no object's state happens here,
// before a Durable Object is looked up.
export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const path = new URL(request.url).pathname;
    // Rooms and the ingress are open services: nothing is registered.
    const room = ROOM_PATH.exec(path);
    if (room !== null) return openRoom(request, env, room[1], room[2] !== undefined);
    const ingress = ingressPath(path);
    if (ingress !== null) return ingressRequest(request, env, ingress.id);
    const socket = INGRESS_SOCKET_PATH.exec(path);
    if (socket !== null) return openHost(request, env, env.INGRESS, socket[1], "ingress secret refused");
    return refuse(404, "unknown path");
  },
} satisfies ExportedHandler<Env>;

// openRoom admits a table room request before its Durable Object: a host
// proves the room's secret, and its address is within the limits of room
// opens; a player needs nothing more.
async function openRoom(request: Request, env: Env, room: string, host: boolean): Promise<Response> {
  if (host) return openHost(request, env, env.ROOM, room, "room secret refused");
  if (request.method !== "GET") return refuse(405, "method not allowed");
  if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket") return refuse(426, "WebSocket upgrade required");
  return env.ROOM.get(env.ROOM.idFromName(room)).fetch(request);
}

// proveSecret reports whether a request's bearer secret proves id: its
// SHA-256 (hex) is id.
async function proveSecret(request: Request, id: string): Promise<boolean> {
  const auth = request.headers.get("Authorization");
  const proved = auth?.startsWith("Bearer ") ? await roomOf(auth.slice("Bearer ".length)) : null;
  const got = new TextEncoder().encode(proved ?? "");
  const want = new TextEncoder().encode(id);
  return got.byteLength === want.byteLength && crypto.subtle.timingSafeEqual(got, want);
}

// openHost admits a host socket, a room's (openRoom) or a Mac's ingress
// socket: the secret proves id, and the socket holds a lease of its
// address's open rooms until it closes; the object learns the lease from
// the Worker only (leaseOf).
async function openHost(request: Request, env: Env, ns: DurableObjectNamespace<Room | Ingress>, id: string, refused: string): Promise<Response> {
  if (request.method !== "GET") return refuse(405, "method not allowed");
  if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket") return refuse(426, "WebSocket upgrade required");
  if (!(await proveSecret(request, id))) return refuse(401, refused);
  const address = addressKey(request.headers.get("CF-Connecting-IP"));
  const lease = crypto.randomUUID();
  const limited = await env.ADDRESS.get(env.ADDRESS.idFromName(address)).open(lease, Date.now());
  if (limited !== null) return refuse(429, limited.reason, { "Retry-After": String(limited.retryAfter) });
  const forwarded = new Request(request);
  forwarded.headers.set(LEASE_HEADER, JSON.stringify({ address, lease }));
  return ns.get(ns.idFromName(id)).fetch(forwarded);
}

// ingressRequest admits a public request within its address's rate
// and hands it to its ingress.
async function ingressRequest(request: Request, env: Env, id: string): Promise<Response> {
  const address = addressKey(request.headers.get("CF-Connecting-IP"));
  if (!(await env.ADDRESS.get(env.ADDRESS.idFromName(address)).request(Date.now()))) {
    return refuse(429, "too many requests from this address", { "Retry-After": "60" });
  }
  const forwarded = new Request(request);
  forwarded.headers.delete(LEASE_HEADER);
  return env.INGRESS.get(env.INGRESS.idFromName(id)).fetch(forwarded);
}

// LEASE_HEADER carries a host socket's lease from the Worker to its room.
const LEASE_HEADER = "Cuejack-Room-Lease";

// leaseOf is the lease openHost gave a host socket's request.
function leaseOf(request: Request): { address?: string; lease?: string } {
  return JSON.parse(request.headers.get(LEASE_HEADER) ?? "{}") as { address?: string; lease?: string };
}

// releaseLease gives a host socket's lease back to its address's counter
// when the socket stops being live.
function releaseLease(ctx: DurableObjectState, env: Env, s: Limits): void {
  if (s.address === undefined || s.lease === undefined) return;
  ctx.waitUntil(env.ADDRESS.get(env.ADDRESS.idFromName(s.address)).close(s.lease).catch(() => {}));
}

// ageAlarm ends a host socket at MAX_SOCKET_AGE_MS, else sets
// the alarm again for then.
async function ageAlarm(ctx: DurableObjectState, host: (MacState & { ws: WebSocket }) | null, end: (ws: WebSocket) => void): Promise<void> {
  if (host === null) return;
  const due = (host.opened ?? 0) + MAX_SOCKET_AGE_MS;
  if (Date.now() >= due) end(host.ws);
  else await ctx.storage.setAlarm(due);
}

// Attachments: the bounded routing state of each socket, kept through
// hibernation. A host socket (a room's host, a Mac's ingress socket) has the
// tags "mac" and "of:<id>"; a player socket has "of:<id>" of the host socket
// it came in on. They also carry when they opened and their frame budget.
type Limits = { opened?: number; bucket?: Bucket; address?: string; lease?: string };
type MacState = { role: "mac"; id: string; live: boolean } & Limits;
type DeviceState = { role: "device"; mac: string; channel: string | null; done: boolean } & Limits;
type State = MacState | DeviceState;

function state(ws: WebSocket): State {
  return ws.deserializeAttachment() as State;
}

function close(ws: WebSocket, code: number, reason: string): void {
  try {
    ws.close(code, reason);
  } catch {
    // Already closed.
  }
}

// Room is one room: its host's socket (a table's host, a Mac for its phones
// or for paired Macs) and the players' sockets it carries. It exists only
// while its host is connected and stores nothing but the alarm that ends its
// host socket at MAX_SOCKET_AGE_MS. It has no fields: after hibernation a new
// instance routes from the sockets' tags and attachments alone.
export class Room extends DurableObject<Env> {
  async fetch(request: Request): Promise<Response> {
    const match = ROOM_PATH.exec(new URL(request.url).pathname);
    if (match === null) return refuse(404, "unknown path");
    const now = Date.now();
    if (match[2] === undefined) return this.acceptPlayer({ bucket: { tokens: PLAYER_BURST, at: now } });
    // The host socket, and so every player socket of it, lives at most
    // MAX_SOCKET_AGE_MS: the alarm closes it.
    await this.ctx.storage.setAlarm(now + MAX_SOCKET_AGE_MS);
    return this.acceptHost({ opened: now, bucket: { tokens: HOST_BURST, at: now }, ...leaseOf(request) });
  }

  async alarm(): Promise<void> {
    return ageAlarm(this.ctx, this.liveHost(), (ws) => this.endHost(ws, 1000, "socket age limit"));
  }

  // check spends a frame of the socket's budget and reports whether the
  // socket may go on (it closed it otherwise).
  private check(ws: WebSocket, s: State): boolean {
    const now = Date.now();
    const host = s.role === "mac";
    const bucket = spend(s.bucket ?? { tokens: 0, at: now }, host ? HOST_RATE : PLAYER_RATE, host ? HOST_BURST : PLAYER_BURST, now);
    if (bucket === null) {
      if (host) this.endHost(ws, 1008, "frame rate limit");
      else this.endPlayer(ws, 1008, "frame rate limit");
      return false;
    }
    ws.serializeAttachment({ ...state(ws), bucket });
    return true;
  }

  // A second host socket replaces the first, which may be half open.
  private acceptHost(limits: Limits): Response {
    for (const old of this.ctx.getWebSockets("mac")) this.endHost(old, 1008, "replaced");
    const [client, server] = Object.values(new WebSocketPair());
    const id = crypto.randomUUID();
    this.ctx.acceptWebSocket(server, ["mac", "of:" + id]);
    server.serializeAttachment({ role: "mac", id, live: true, ...limits } satisfies MacState);
    return new Response(null, { status: 101, webSocket: client });
  }

  private acceptPlayer(limits: Limits): Response {
    const host = this.liveHost();
    if (host === null) return refuse(503, "host away");
    // The cap counts sockets, not routing state: every socket still
    // attached other than the live host's, closing ones (a peer that never
    // answers Close) and those of an earlier host socket included. A slot
    // frees only when the runtime removes the socket.
    if (this.ctx.getWebSockets().filter((ws) => ws !== host.ws).length >= ROOM_MAX_PLAYERS) {
      return refuse(503, "room full", { "Retry-After": "5" });
    }
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server, ["of:" + host.id]);
    server.serializeAttachment({ role: "device", mac: host.id, channel: null, done: false, ...limits } satisfies DeviceState);
    return new Response(null, { status: 101, webSocket: client });
  }

  private liveHost(id?: string): (MacState & { ws: WebSocket }) | null {
    for (const ws of this.ctx.getWebSockets(id === undefined ? "mac" : "of:" + id)) {
      const s = state(ws);
      if (s?.role === "mac" && s.live) return { ...s, ws };
    }
    return null;
  }

  // players gives the player sockets of a host socket that have not ended.
  private players(mac: string): { ws: WebSocket; s: DeviceState }[] {
    const out: { ws: WebSocket; s: DeviceState }[] = [];
    for (const ws of this.ctx.getWebSockets("of:" + mac)) {
      const s = state(ws);
      if (s?.role === "device" && !s.done) out.push({ ws, s });
    }
    return out;
  }

  // endHost ends a host socket and closes every player socket it carries.
  private endHost(ws: WebSocket, code: number, reason: string): void {
    const s = state(ws);
    if (s?.role !== "mac") return;
    if (s.live) {
      ws.serializeAttachment({ ...s, live: false } satisfies MacState);
      releaseLease(this.ctx, this.env, s);
      for (const d of this.players(s.id)) {
        d.ws.serializeAttachment({ ...d.s, done: true } satisfies DeviceState);
        close(d.ws, 1001, "host away");
      }
    }
    close(ws, code, reason);
  }

  // endPlayer ends a player socket once; a bound one sends end to its host.
  private endPlayer(ws: WebSocket, code: number, reason: string): void {
    const s = state(ws);
    if (s?.role !== "device" || s.done) {
      close(ws, code, reason);
      return;
    }
    ws.serializeAttachment({ ...s, done: true } satisfies DeviceState);
    close(ws, code, reason);
    const host = this.liveHost(s.mac);
    if (s.channel !== null && host !== null) this.sendHost(host.ws, endFrame(s.channel));
  }

  private sendHost(ws: WebSocket, frame: Uint8Array): void {
    try {
      ws.send(frame);
    } catch {
      this.endHost(ws, 1011, "send failed");
    }
  }

  async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    const s = state(ws);
    if (s?.role === "mac") this.fromHost(ws, s, message);
    else if (s?.role === "device") this.fromPlayer(ws, s, message);
    else close(ws, 1011, "unknown socket");
  }

  private fromHost(ws: WebSocket, s: MacState, message: string | ArrayBuffer): void {
    if (!s.live || !this.check(ws, s)) return;
    if (typeof message === "string") return this.endHost(ws, 1003, "binary frames only");
    if (message.byteLength > MAX_FRAME) return this.endHost(ws, 1009, "frame too big");
    const frame = new Uint8Array(message);
    const h = header(frame);
    if (h === null) return this.endHost(ws, 1008, "bad frame header");
    if (h.kind !== KIND_END && h.kind !== KIND_MAC_HELLO && h.kind !== KIND_REJECT && h.kind !== KIND_DATA) return;
    const device = this.players(s.id).find((d) => d.s.channel === h.channel);
    if (device === undefined) return;
    if (h.kind === KIND_END) return this.endPlayer(device.ws, 1000, "ended by the Mac");
    try {
      device.ws.send(frame);
    } catch {
      this.endPlayer(device.ws, 1011, "send failed");
    }
  }

  private fromPlayer(ws: WebSocket, s: DeviceState, message: string | ArrayBuffer): void {
    if (s.done || !this.check(ws, s)) return;
    if (typeof message === "string") return this.endPlayer(ws, 1003, "binary frames only");
    if (message.byteLength > MAX_FRAME) return this.endPlayer(ws, 1009, "frame too big");
    const frame = new Uint8Array(message);
    const h = header(frame);
    if (h === null) return this.endPlayer(ws, 1008, "bad frame header");
    const host = this.liveHost(s.mac);
    if (host === null) return this.endPlayer(ws, 1001, "host away");
    if (s.channel === null) {
      if (h.kind !== KIND_CLIENT_HELLO) return this.endPlayer(ws, 1008, "the first frame must be a client hello");
      if (this.players(s.mac).some((d) => d.s.channel === h.channel)) {
        return this.endPlayer(ws, 1008, "channel id in use");
      }
      ws.serializeAttachment({ ...state(ws), channel: h.channel } as DeviceState);
    } else if (h.kind !== KIND_DATA || h.channel !== s.channel) {
      return this.endPlayer(ws, 1008, "frame of another kind or channel");
    }
    this.sendHost(host.ws, frame);
  }

  async webSocketClose(ws: WebSocket, code: number, reason: string): Promise<void> {
    this.ended(ws);
  }

  async webSocketError(ws: WebSocket): Promise<void> {
    this.ended(ws);
  }

  private ended(ws: WebSocket): void {
    const s = state(ws);
    if (s?.role === "mac") this.endHost(ws, 1000, "");
    else this.endPlayer(ws, 1000, "");
  }
}

// Address counts one client address's open rooms: a lease per host socket,
// from its open until the room gives it back at the socket's close, and the
// address's opens in the last minute. A lease older than MAX_SOCKET_AGE_MS
// and a grace is of a socket the room's alarm closed even if its close was
// not heard. It keeps at most ROOMS_PER_ADDRESS + OPENS_PER_MINUTE rows,
// and its alarm deletes them once none is current.
export class Address extends DurableObject<Env> {
  // The address's ingress requests: in memory only, so an evicted object
  // (one idle for a while) starts with a full bucket.
  private requests: Bucket | null = null;

  async request(now: number): Promise<boolean> {
    const b = spend(this.requests ?? { tokens: INGRESS_PER_ADDRESS, at: now }, INGRESS_PER_ADDRESS / 60, INGRESS_PER_ADDRESS, now);
    if (b === null) return false;
    this.requests = b;
    return true;
  }

  private tables(now: number) {
    const sql = this.ctx.storage.sql;
    sql.exec("CREATE TABLE IF NOT EXISTS leases(lease TEXT PRIMARY KEY, opened INTEGER NOT NULL)");
    sql.exec("CREATE TABLE IF NOT EXISTS opens(at INTEGER NOT NULL)");
    sql.exec("DELETE FROM leases WHERE opened <= ?", now - MAX_SOCKET_AGE_MS - LEASE_GRACE_MS);
    sql.exec("DELETE FROM opens WHERE at <= ?", now - 60_000);
    return sql;
  }

  async open(lease: string, now: number): Promise<{ reason: string; retryAfter: number } | null> {
    const sql = this.tables(now);
    const opens = sql.exec<{ n: number }>("SELECT count(*) AS n FROM opens").one().n;
    if (opens >= OPENS_PER_MINUTE) return { reason: "too many room opens from this address", retryAfter: 60 };
    const rooms = sql.exec<{ n: number }>("SELECT count(*) AS n FROM leases").one().n;
    if (rooms >= ROOMS_PER_ADDRESS) return { reason: "too many open rooms from this address", retryAfter: 60 };
    sql.exec("INSERT INTO opens(at) VALUES (?)", now);
    sql.exec("INSERT INTO leases(lease, opened) VALUES (?, ?)", lease, now);
    await this.ctx.storage.setAlarm(now + MAX_SOCKET_AGE_MS + LEASE_GRACE_MS);
    return null;
  }

  async close(lease: string): Promise<void> {
    this.tables(Date.now()).exec("DELETE FROM leases WHERE lease = ?", lease);
  }

  async alarm(): Promise<void> {
    const now = Date.now();
    const next = this.tables(now).exec<{ at: number | null }>("SELECT max(opened) AS at FROM leases").one().at;
    if (next === null) await this.ctx.storage.deleteAll();
    else await this.ctx.storage.setAlarm(next + MAX_SOCKET_AGE_MS + LEASE_GRACE_MS);
  }
}

// LEASE_GRACE_MS covers a late age alarm of a room.
const LEASE_GRACE_MS = 5 * 60 * 1000;

// Exchange is one public request in flight at an ingress. It
// holds a slot from its admission until the Mac's last frame for it (end
// or reset) or the end of the socket. done ends the client's side: before
// the head with a refusal, after it by closing or failing the body.
// macTimer is the Mac's deadline: for its head, or for its answer to the
// relay's reset; past it the Mac is stalled.
type Exchange = {
  id: Uint8Array;
  // page: the consent page's GET, which a Mac away answers with a page
  // that reloads itself.
  page: boolean;
  // sent: the Mac got the request (its head, body and end).
  sent: boolean;
  head: boolean;
  done: boolean;
  resetSent: boolean;
  answer: (r: Response) => void;
  body: ReadableStreamDefaultController<Uint8Array> | null;
  lifeTimer: ReturnType<typeof setTimeout> | null;
  macTimer: ReturnType<typeof setTimeout> | null;
};

// Ingress is one Mac's ingress: its one socket and the public requests in
// flight on it. The socket's state is in its attachment, as a room's host;
// the requests are in memory, which the object keeps while a request is
// open; a frame of a request it does not know is dropped.
export class Ingress extends DurableObject<Env> {
  private exchanges = new Map<string, Exchange>();
  private rate: Bucket | null = null;

  async fetch(request: Request): Promise<Response> {
    const url = new URL(request.url);
    if (INGRESS_SOCKET_PATH.test(url.pathname)) return this.acceptMac(request);
    const target = ingressPath(url.pathname);
    if (target === null) return refuse(404, "unknown path");
    return this.forward(request, target.forward + url.search, url.host, request.method === "GET" && target.forward === CONSENT_PATH);
  }

  private acceptMac(request: Request): Response {
    for (const old of this.ctx.getWebSockets("mac")) this.endMac(old, 1008, "replaced");
    const now = Date.now();
    const [client, server] = Object.values(new WebSocketPair());
    this.ctx.acceptWebSocket(server, ["mac"]);
    server.serializeAttachment({ role: "mac", id: crypto.randomUUID(), live: true, opened: now, bucket: { tokens: HOST_BURST, at: now }, ...leaseOf(request) } satisfies MacState);
    this.ctx.waitUntil(this.ctx.storage.setAlarm(now + MAX_SOCKET_AGE_MS));
    return new Response(null, { status: 101, webSocket: client });
  }

  private liveMac(): (MacState & { ws: WebSocket }) | null {
    for (const ws of this.ctx.getWebSockets("mac")) {
      const s = state(ws) as MacState;
      if (s?.live) return { ...s, ws };
    }
    return null;
  }

  private timeouts(): { head: number; request: number } {
    const [head, req] = (this.env.INGRESS_TIMEOUTS_MS ?? "").split(",").map(Number);
    return { head: head > 0 ? head : INGRESS_HEAD_TIMEOUT_MS, request: req > 0 ? req : INGRESS_MAX_REQUEST_MS };
  }

  private async forward(request: Request, path: string, host: string, page: boolean): Promise<Response> {
    const now = Date.now();
    const rate = spend(this.rate ?? { tokens: INGRESS_PER_ID, at: now }, INGRESS_PER_ID / 60, INGRESS_PER_ID, now);
    if (rate === null) return refuse(429, "too many requests for this computer", { "Retry-After": "60" });
    this.rate = rate;
    if (this.liveMac() === null) return away(page);
    const fields = forwardRequest([...request.headers] as Field[]);
    const head = new TextEncoder().encode(JSON.stringify({ method: request.method, host, path, headers: fields }));
    if (head.byteLength > INGRESS_MAX_HEAD) return refuse(431, "request header fields too large");
    if (Number(request.headers.get("Content-Length") ?? 0) > INGRESS_MAX_BODY) return refuse(413, "request body too large");
    if (this.exchanges.size >= INGRESS_MAX_IN_FLIGHT) return refuse(503, "too many requests in flight", { "Retry-After": "5" });
    // Admission first: the request holds a slot while its body is read,
    // under the head timeout from now, with its limit held while it is
    // read; its lifetime starts now too.
    const id = crypto.getRandomValues(new Uint8Array(16));
    const key = hex(id);
    let answer!: (r: Response) => void;
    const answered = new Promise<Response>((resolve) => (answer = resolve));
    const x: Exchange = { id, page, sent: false, head: false, done: false, resetSent: false, answer, body: null, lifeTimer: null, macTimer: null };
    this.exchanges.set(key, x);
    const t = this.timeouts();
    x.lifeTimer = setTimeout(() => this.abandon(key, x, refuse(504, "the computer did not answer in time")), t.request);
    // One way out for a request the Mac never got, whatever ends it: a
    // refusal, a timeout, a read that fails (the client left) or the
    // socket's end. Once it is sent, only the Mac's last frame or the
    // socket's end frees its slot.
    try {
      const body = await readBody(request, now + t.head);
      if (x.done) return answered;
      if (body === "large") this.finish(x, refuse(413, "request body too large"), true);
      else if (body === "slow") this.finish(x, refuse(408, "request body too slow"), true);
      else this.send(key, x, head, body, t.head);
    } catch {
      this.finish(x, refuse(400, "the request body could not be read"), true);
    } finally {
      if (!x.sent) this.released(key, x);
    }
    return answered;
  }

  // send gives the Mac a request whose body was read. The runtime shows no
  // bytes the Mac has not read: a Mac that does not answer in time is
  // stalled, and its socket closes with what is queued.
  private send(key: string, x: Exchange, head: Uint8Array, body: Uint8Array, headTimeout: number): void {
    const mac = this.liveMac();
    if (mac === null) return this.finish(x, away(x.page), true);
    const frames = [httpFrame(x.id, HTTP_HEAD, head)];
    for (let i = 0; i < body.byteLength; i += MAX_HTTP_CHUNK) frames.push(httpFrame(x.id, HTTP_BODY, body.subarray(i, i + MAX_HTTP_CHUNK)));
    frames.push(httpFrame(x.id, HTTP_END));
    x.sent = true;
    try {
      for (const f of frames) mac.ws.send(f);
    } catch {
      return this.endMac(mac.ws, 1011, "send failed");
    }
    x.macTimer = setTimeout(() => this.stalled(key, x), headTimeout);
  }

  // finish ends an exchange's client side once: before its head with
  // response (a refusal), after it by closing or failing its body. Its
  // slot stays until the Mac's last frame for it.
  private finish(x: Exchange, response: Response | null, error: boolean): void {
    if (x.done) return;
    x.done = true;
    clearTimeout(x.lifeTimer);
    if (!x.head) x.answer(response ?? refuse(502, "the computer failed the request"));
    else if (error) x.body?.error(new Error("the answer was cut"));
    else x.body?.close();
  }

  // abandon ends an exchange's client side and resets it at the Mac, once;
  // the Mac's reset must answer within the head timeout.
  private abandon(key: string, x: Exchange, response: Response | null): void {
    this.finish(x, response, true);
    // A request the Mac never got is released where it was admitted.
    if (!x.sent || x.resetSent || this.exchanges.get(key) !== x) return;
    x.resetSent = true;
    clearTimeout(x.macTimer);
    x.macTimer = setTimeout(() => this.stalled(key, x), this.timeouts().head);
    try {
      this.liveMac()?.ws.send(httpFrame(x.id, HTTP_RESET));
    } catch {
      // The socket's end fails the rest.
    }
  }

  // stalled ends a Mac that did not answer a request in time: the socket
  // closes, and with it every frame still queued for it; the Mac opens it
  // again.
  private stalled(key: string, x: Exchange): void {
    if (this.exchanges.get(key) !== x) return;
    this.finish(x, refuse(504, "the computer did not answer in time"), true);
    const mac = this.liveMac();
    if (mac !== null) this.endMac(mac.ws, 1008, "the computer did not answer in time");
  }

  // released frees an exchange's slot at the Mac's last frame for it.
  private released(key: string, x: Exchange): void {
    clearTimeout(x.macTimer);
    clearTimeout(x.lifeTimer);
    this.exchanges.delete(key);
  }

  async webSocketMessage(ws: WebSocket, message: string | ArrayBuffer): Promise<void> {
    const s = state(ws) as MacState;
    if (!s?.live) return;
    const now = Date.now();
    const bucket = spend(s.bucket ?? { tokens: 0, at: now }, HOST_RATE, HOST_BURST, now);
    if (bucket === null) return this.endMac(ws, 1008, "frame rate limit");
    ws.serializeAttachment({ ...s, bucket });
    if (typeof message === "string") return this.endMac(ws, 1003, "binary frames only");
    if (message.byteLength > MAX_FRAME) return this.endMac(ws, 1009, "frame too big");
    const f = parseHTTP(new Uint8Array(message));
    if (f === null) return this.endMac(ws, 1008, "bad ingress frame");
    const x = this.exchanges.get(f.id);
    if (x === undefined) return;
    if (f.op === HTTP_END || f.op === HTTP_RESET) {
      this.released(f.id, x);
      return this.finish(x, null, f.op === HTTP_RESET);
    }
    if (x.done) return;
    if ((f.op === HTTP_HEAD) === x.head) return this.abandon(f.id, x, null);
    if (f.op === HTTP_HEAD) {
      clearTimeout(x.macTimer);
      return this.answer(f.id, x, f.payload);
    }
    try {
      x.body?.enqueue(f.payload.slice());
    } catch {
      return this.abandon(f.id, x, null);
    }
    // The client reads slower than the Mac sends.
    if ((x.body?.desiredSize ?? 0) < 0) this.abandon(f.id, x, null);
  }

  private answer(key: string, x: Exchange, payload: Uint8Array): void {
    let head: { status?: unknown; headers?: unknown };
    try {
      head = JSON.parse(new TextDecoder().decode(payload));
    } catch {
      return this.abandon(key, x, null);
    }
    const status = head.status;
    const fields = head.headers;
    if (typeof status !== "number" || !Number.isInteger(status) || status < 200 || status > 599 || !Array.isArray(fields) ||
      !fields.every((f) => Array.isArray(f) && f.length === 2 && typeof f[0] === "string" && typeof f[1] === "string")) {
      return this.abandon(key, x, null);
    }
    const headers = new Headers();
    try {
      for (const [n, v] of forwardResponse(fields as Field[])) headers.append(n, v);
    } catch {
      return this.abandon(key, x, null);
    }
    x.head = true;
    const self = this;
    const nullBody = status === 204 || status === 205 || status === 304;
    const stream = new ReadableStream<Uint8Array>(
      {
        start(c) {
          x.body = c;
        },
        // The client left: the Mac's handler is told (reset).
        cancel() {
          self.abandon(key, x, null);
        },
      },
      { highWaterMark: INGRESS_MAX_BACKLOG, size: (c) => c.byteLength },
    );
    x.answer(new Response(nullBody ? null : stream, { status, headers }));
  }

  private endMac(ws: WebSocket, code: number, reason: string): void {
    const s = state(ws) as MacState;
    if (s?.live) {
      ws.serializeAttachment({ ...s, live: false } satisfies MacState);
      releaseLease(this.ctx, this.env, s);
      for (const [key, x] of [...this.exchanges]) {
        this.released(key, x);
        this.finish(x, away(x.page, 502, "the computer's connection ended"), true);
      }
    }
    close(ws, code, reason);
  }

  async webSocketClose(ws: WebSocket): Promise<void> {
    this.endMac(ws, 1000, "");
  }

  async webSocketError(ws: WebSocket): Promise<void> {
    this.endMac(ws, 1000, "");
  }

  async alarm(): Promise<void> {
    return ageAlarm(this.ctx, this.liveMac(), (ws) => this.endMac(ws, 1000, "socket age limit"));
  }
}

// readBody reads a request's body until the deadline (ms since the
// epoch): "large" past INGRESS_MAX_BODY, which holds while it is read,
// "slow" past the deadline.
async function readBody(request: Request, deadline: number): Promise<Uint8Array | "large" | "slow"> {
  if (request.body === null) return new Uint8Array();
  const parts: Uint8Array[] = [];
  let n = 0;
  const reader = request.body.getReader();
  let timer: ReturnType<typeof setTimeout> | null = null;
  const late = new Promise<"slow">((resolve) => (timer = setTimeout(() => resolve("slow"), Math.max(0, deadline - Date.now()))));
  try {
    for (;;) {
      const r = await Promise.race([reader.read(), late]);
      if (r === "slow" || n > INGRESS_MAX_BODY) {
        reader.cancel().catch(() => {});
        return r === "slow" ? "slow" : "large";
      }
      if (r.done) break;
      n += r.value.byteLength;
      if (n > INGRESS_MAX_BODY) {
        reader.cancel().catch(() => {});
        return "large";
      }
      parts.push(r.value);
    }
  } finally {
    clearTimeout(timer);
  }
  const b = new Uint8Array(n);
  let at = 0;
  for (const p of parts) {
    b.set(p, at);
    at += p.byteLength;
  }
  return b;
}
