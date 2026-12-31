// The relay service protocol at the Cloudflare relay. The Worker's main module may export only handlers
// and classes, so the protocol and its checks live here.

export const VERSION = 1;
export const KIND_CLIENT_HELLO = 1;
export const KIND_MAC_HELLO = 2;
export const KIND_REJECT = 3;
export const KIND_DATA = 4;
export const KIND_END = 0x80;
export const CHANNEL_ID_SIZE = 16;
export const HEADER_SIZE = 2 + CHANNEL_ID_SIZE;
export const MAX_FRAME = 65536;
export function hex(b: Uint8Array): string {
  let s = "";
  for (const x of b) s += x.toString(16).padStart(2, "0");
  return s;
}

// header gives a frame's kind and channel id (hex), or null for a frame
// shorter than the header or of another version.
export function header(frame: Uint8Array): { kind: number; channel: string } | null {
  if (frame.byteLength < HEADER_SIZE || frame[0] !== VERSION) return null;
  return { kind: frame[1], channel: hex(frame.subarray(2, HEADER_SIZE)) };
}

export function endFrame(channel: string): Uint8Array {
  const b = new Uint8Array(HEADER_SIZE);
  b[0] = VERSION;
  b[1] = KIND_END;
  for (let i = 0; i < CHANNEL_ID_SIZE; i++) b[2 + i] = parseInt(channel.slice(2 * i, 2 * i + 2), 16);
  return b;
}

// Rooms: an open service, nothing is registered. A host opens
// its room with the room's secret; players reach the room by its id. The
// limits are the same in devrelay
// (internal/relay/testdata/room-limits.json).
export const ROOM_PATH = /^\/v1\/table\/([0-9a-f]{64})(\/host)?$/;
// 32 players and 16 more in a handshake, a preview, a join or a leave.
export const ROOM_MAX_PLAYERS = 48;
// Frames per second and burst of one socket (a token bucket).
export const HOST_RATE = 200;
export const HOST_BURST = 2000;
export const PLAYER_RATE = 20;
export const PLAYER_BURST = 200;
// A room's host socket, and with it its players, lives at most this
// long: the room's alarm closes it; the host then opens the room again.
export const MAX_SOCKET_AGE_MS = 24 * 60 * 60 * 1000;
// Per client address: open rooms (host sockets), and room opens in the
// last minute.
export const ROOMS_PER_ADDRESS = 64;
export const OPENS_PER_MINUTE = 60;
const ROOM_SECRET = /^[A-Za-z0-9_-]{43}$/;

// roomOf gives the room id that a host's secret proves: the SHA-256 (hex)
// of the secret's text, or null for a secret of another form.
export async function roomOf(secret: string): Promise<string | null> {
  if (!ROOM_SECRET.test(secret)) return null;
  return hex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(secret))));
}

// addressKey is the client address a limit counts: an IPv4 address, or
// the /64 prefix of an IPv6 address (one host usually holds a /64).
export function addressKey(ip: string | null): string {
  if (ip === null || ip === "") return "unknown";
  if (!ip.includes(":")) return ip;
  const [head, tail = ""] = ip.toLowerCase().split("::");
  const h = head === "" ? [] : head.split(":");
  const t = tail === "" ? [] : tail.split(":");
  const groups = ip.includes("::") ? [...h, ...Array(Math.max(0, 8 - h.length - t.length)).fill("0"), ...t] : h;
  return groups.slice(0, 4).map((g) => g.replace(/^0+(?=.)/, "")).join(":") + "::/64";
}

// Bucket is a socket's frame budget: tokens at the time at (ms).
export type Bucket = { tokens: number; at: number };

// spend takes one frame from a bucket of rate per second up to burst,
// or gives null when none is left.
export function spend(b: Bucket, rate: number, burst: number, now: number): Bucket | null {
  const tokens = Math.min(burst, b.tokens + (Math.max(0, now - b.at) * rate) / 1000);
  return tokens < 1 ? null : { tokens: tokens - 1, at: now };
}

// The ingress: an open service too. The Mac opens
// its ingress socket with the secret whose SHA-256 is the id (as a room's
// host, roomOf); public HTTPS requests under /o/{id}/ go to it as KIND_HTTP
// frames, plaintext between the relay and the Mac. The limits are the same
// in devrelay (internal/relay/testdata/ingress-limits.json).
export const KIND_HTTP = 0x81;
export const HTTP_HEAD = 1;
export const HTTP_BODY = 2;
export const HTTP_END = 3;
export const HTTP_RESET = 4;
export const MAX_HTTP_CHUNK = MAX_FRAME - HEADER_SIZE - 1;
export const INGRESS_SOCKET_PATH = /^\/v1\/ingress\/([0-9a-f]{64})$/;
const INGRESS_PUBLIC_PATH = /^\/o\/([0-9a-f]{64})(\/.*)?$/;
const INGRESS_WELL_KNOWN = /^\/\.well-known\/(oauth-protected-resource|oauth-authorization-server|openid-configuration)\/o\/([0-9a-f]{64})(\/.*)?$/;
export const INGRESS_MAX_BODY = 1 << 20;
export const INGRESS_MAX_HEAD = 16 << 10;
export const INGRESS_MAX_IN_FLIGHT = 32;
// Requests per minute per ingress id and per client address: token
// buckets of that burst, refilled over a minute.
export const INGRESS_PER_ID = 600;
export const INGRESS_PER_ADDRESS = 300;
export const INGRESS_HEAD_TIMEOUT_MS = 120_000;
export const INGRESS_MAX_REQUEST_MS = 600_000;
// The answer's bytes the relay holds for a client that reads slower
// than the Mac sends.
export const INGRESS_MAX_BACKLOG = 1 << 20;
// Every answer runs in an opaque origin: the relay's origin serves every
// owner's pages, so one owner's page reaches no other's.
export const INGRESS_SANDBOX = "sandbox allow-forms allow-scripts";

// The consent page's path at the Mac (internal/oauth PathAuthorize). While
// the Mac is away, a GET of it gets RECONNECTING_PAGE instead of the plain
// refusal: the page reloads itself every 2 s, so the consent flow goes on
// when the Mac's socket is back.
export const CONSENT_PATH = "/authorize";
export const RECONNECTING_PAGE = `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="refresh" content="2">
<title>Reconnecting to your computer</title>
<style>body{margin:0;font-family:-apple-system,system-ui,sans-serif;color:#111;text-align:center;padding:56px 28px}p{color:#555}</style>
</head><body><h1>Reconnecting to your computer…</h1><p>This page tries again every 2 seconds.</p></body></html>
`;

export type Field = [string, string];

// ingressPath reads a public request's path: the id and the path the Mac
// gets, or null. `/o/{id}/rest` gives `/rest`; the well-known
// forms that RFC 8414 and RFC 9728 build for an issuer or a resource
// under the prefix give `/.well-known/{name}/rest`.
export function ingressPath(path: string): { id: string; forward: string } | null {
  let m = INGRESS_PUBLIC_PATH.exec(path);
  if (m !== null) return { id: m[1], forward: "/" + (m[2] ?? "").replace(/^\//, "") };
  m = INGRESS_WELL_KNOWN.exec(path);
  if (m !== null) return { id: m[2], forward: "/.well-known/" + m[1] + (m[3] ?? "") };
  return null;
}

const HOP_BY_HOP = ["connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade"];

function dropped(fields: Field[]): Set<string> {
  const drop = new Set(HOP_BY_HOP);
  for (const [n, v] of fields) {
    if (n.toLowerCase() === "connection") for (const x of v.split(",")) drop.add(x.trim().toLowerCase());
  }
  return drop;
}

// forwardRequest gives the request fields the Mac gets: no hop-by-hop field
// or one that Connection names, no host (the head's own field) or
// content-length, no cookie (the origin is shared by every owner), and none
// of the relay's own.
export function forwardRequest(fields: Field[]): Field[] {
  const drop = dropped(fields);
  return fields.filter(([n]) =>
    !(drop.has(n) || n === "host" || n === "content-length" || n === "cookie" || n === "x-real-ip" || n === "forwarded" ||
      n === "cdn-loop" || n.startsWith("cf-") || n.startsWith("x-forwarded-") || n.startsWith("cuejack-")));
}

// forwardResponse gives the answer's fields the client gets: no
// hop-by-hop field or one that Connection names, no content-length (the
// relay streams), no set-cookie; and the sandbox policy.
export function forwardResponse(fields: Field[]): Field[] {
  const drop = dropped(fields);
  const out: Field[] = [];
  for (const [name, v] of fields) {
    const n = name.toLowerCase();
    if (!drop.has(n) && n !== "content-length" && n !== "set-cookie") out.push([n, v]);
  }
  out.push(["content-security-policy", INGRESS_SANDBOX]);
  return out;
}

export function httpFrame(id: Uint8Array, op: number, payload?: Uint8Array): Uint8Array {
  const b = new Uint8Array(HEADER_SIZE + 1 + (payload?.byteLength ?? 0));
  b[0] = VERSION;
  b[1] = KIND_HTTP;
  b.set(id, 2);
  b[HEADER_SIZE] = op;
  if (payload !== undefined) b.set(payload, HEADER_SIZE + 1);
  return b;
}

// parseHTTP reads an ingress frame, or gives null for another kind, an
// unknown op, a head or body without bytes, or an end or reset with a
// payload.
export function parseHTTP(frame: Uint8Array): { id: string; op: number; payload: Uint8Array } | null {
  const h = header(frame);
  if (h === null || h.kind !== KIND_HTTP || frame.byteLength < HEADER_SIZE + 1) return null;
  const op = frame[HEADER_SIZE];
  const payload = frame.subarray(HEADER_SIZE + 1);
  const ok = op === HTTP_HEAD || op === HTTP_BODY ? payload.byteLength > 0 : (op === HTTP_END || op === HTTP_RESET) && payload.byteLength === 0;
  return ok ? { id: h.channel, op, payload } : null;
}
