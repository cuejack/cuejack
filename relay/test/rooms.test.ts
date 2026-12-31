// Rooms at the Worker boundary, in the Workers runtime. devrelay's
// tests check the same cases in Go (internal/relay/devrelay/rooms_test.go),
// and both read the limits from internal/relay/testdata/room-limits.json.

import { env as bindings, evictDurableObject, runDurableObjectAlarm, runInDurableObject, SELF } from "cloudflare:test";
import { describe, expect, it } from "vitest";
import { standingClock } from "./clock";
import * as main from "../src/index";
import type { Address, Env, Room } from "../src/index";
import {
  addressKey,
  HOST_BURST,
  HOST_RATE,
  MAX_FRAME,
  MAX_SOCKET_AGE_MS,
  OPENS_PER_MINUTE,
  PLAYER_BURST,
  PLAYER_RATE,
  ROOM_MAX_PLAYERS,
  roomOf,
  ROOMS_PER_ADDRESS,
} from "../src/protocol";
import authorizations from "../../internal/relay/testdata/room-authorizations.json";
import limits from "../../internal/relay/testdata/room-limits.json";

const env = bindings as unknown as Env;
const base = "https://relay.test";

function newSecret(): string {
  const b = crypto.getRandomValues(new Uint8Array(32));
  return btoa(String.fromCharCode(...b)).replaceAll("+", "-").replaceAll("/", "_").replace(/=+$/, "");
}

type Event = { data: Uint8Array } | { code: number; reason: string };

class Peer {
  private events: Event[] = [];
  private wake: (() => void) | null = null;

  constructor(readonly ws: WebSocket) {
    ws.binaryType = "arraybuffer";
    ws.accept();
    ws.addEventListener("message", (e) => this.push({ data: new Uint8Array(e.data as ArrayBuffer) }));
    ws.addEventListener("close", (e) => this.push({ code: e.code, reason: e.reason }));
  }

  private push(e: Event) {
    this.events.push(e);
    this.wake?.();
  }

  async next(): Promise<Event> {
    const deadline = Date.now() + 3000;
    while (this.events.length === 0) {
      if (Date.now() > deadline) throw new Error("no event");
      await new Promise<void>((resolve) => {
        this.wake = resolve;
        setTimeout(resolve, 50);
      });
    }
    return this.events.shift()!;
  }

  async frame(): Promise<Uint8Array> {
    const e = await this.next();
    if (!("data" in e)) throw new Error(`closed ${e.code} ${e.reason}`);
    return e.data;
  }

  async closed(): Promise<{ code: number; reason: string }> {
    for (;;) {
      const e = await this.next();
      if ("code" in e) return e;
    }
  }
}

function frame(kind: number, id: number, ...body: number[]): Uint8Array {
  const b = new Uint8Array(18 + body.length);
  b[0] = 1;
  b[1] = kind;
  b[2] = id;
  b.set(body, 18);
  return b;
}

const end = (id: number) => frame(0x80, id);
const AWAY = { code: 1001, reason: "host away" };

// Each test uses its own client address, so the address limits of one
// test do not touch another.
let lastAddress = 0;
const nextAddress = () => `192.0.2.${++lastAddress}`;

async function dial(path: string, headers: Record<string, string> = {}): Promise<Response> {
  const resp = await SELF.fetch(base + path, { headers: { Upgrade: "websocket", ...headers } });
  if (resp.webSocket === null) await resp.arrayBuffer();
  return resp;
}

async function refused(path: string, headers: Record<string, string> = {}): Promise<[number, string, string | null]> {
  const resp = await SELF.fetch(base + path, { headers: { Upgrade: "websocket", ...headers } });
  const body = (await resp.text()).trim();
  if (resp.webSocket !== null) {
    resp.webSocket.accept();
    resp.webSocket.close(1000, "");
  }
  return [resp.status, body, resp.headers.get("Retry-After")];
}

async function open(path: string, headers: Record<string, string> = {}): Promise<Peer> {
  const resp = await dial(path, headers);
  expect(resp.status).toBe(101);
  return new Peer(resp.webSocket!);
}

async function room(address = nextAddress()) {
  const secret = newSecret();
  const id = (await roomOf(secret))!;
  return {
    id,
    secret,
    host: () => open(`/v1/table/${id}/host`, { Authorization: `Bearer ${secret}`, "CF-Connecting-IP": address }),
    player: () => open(`/v1/table/${id}`),
    stub: () => env.ROOM.get(env.ROOM.idFromName(id)),
  };
}

describe("rooms", () => {
  it("serves rooms and the ingress only", async () => {
    for (const path of ["/", "/v1/mac/mac-1", "/v1/device/mac-1", "/v1/table/x"]) expect(await refused(path)).toEqual([404, "unknown path", null]);
  });

  // workerd refuses to start a main module that exports anything else.
  it("exports only the handler and the object classes", () => {
    expect(Object.keys(main).sort()).toEqual(["Address", "Ingress", "Room", "default"]);
  });

  it("uses the limits devrelay uses", () => {
    expect({
      maxPlayers: ROOM_MAX_PLAYERS,
      maxFrame: MAX_FRAME,
      hostRate: HOST_RATE,
      hostBurst: HOST_BURST,
      playerRate: PLAYER_RATE,
      playerBurst: PLAYER_BURST,
      maxSocketAgeSeconds: MAX_SOCKET_AGE_MS / 1000,
      roomsPerAddress: ROOMS_PER_ADDRESS,
      opensPerMinute: OPENS_PER_MINUTE,
    }).toEqual({ ...limits, comment: undefined });
  });

  it("refuses with a status and a reason", async () => {
    const r = await room();
    expect(await refused(`/v1/table/${r.id}`)).toEqual([503, "host away", null]);
    expect(await refused(`/v1/table/${r.id}/host`)).toEqual([401, "room secret refused", null]);
    expect(await refused(`/v1/table/${r.id}/host`, { Authorization: `Bearer ${newSecret()}` })).toEqual([401, "room secret refused", null]);
    expect(await refused(`/v1/table/${r.id}/host`, { Authorization: r.secret })).toEqual([401, "room secret refused", null]);
    expect((await refused(`/v1/table/${r.id.toUpperCase()}`))[0]).toBe(404); // not a room path
    const plain = await SELF.fetch(`${base}/v1/table/${r.id}`);
    await plain.arrayBuffer();
    expect(plain.status).toBe(426);
    const post = await SELF.fetch(`${base}/v1/table/${r.id}`, { method: "POST" });
    await post.arrayBuffer();
    expect(post.status).toBe(405);
  });

  // The cases devrelay's test refuses too.
  it("refuses a malformed host authorization", async () => {
    const r = await room();
    const fill = (t: string) => t.replaceAll("{secret}", r.secret).replaceAll("{other}", newSecret());
    for (const auth of authorizations.refused) {
      const headers: Record<string, string> = auth === null ? {} : { Authorization: fill(auth) };
      expect([auth, await refused(`/v1/table/${r.id}/host`, headers)]).toEqual([auth, [401, "room secret refused", null]]);
    }
    const host = await open(`/v1/table/${r.id}/host`, { Authorization: fill(authorizations.admitted), "CF-Connecting-IP": nextAddress() });
    host.ws.close(1000, "");
  });

  it("forwards between the host and its players, and closes them when the host leaves", async () => {
    const r = await room();
    const host = await r.host();
    const a = await r.player();
    a.ws.send(frame(1, 1, 9));
    expect(await host.frame()).toEqual(frame(1, 1, 9));
    host.ws.send(frame(2, 1, 7));
    expect(await a.frame()).toEqual(frame(2, 1, 7));
    a.ws.send(frame(4, 1, 8));
    expect(await host.frame()).toEqual(frame(4, 1, 8));
    // A second host socket of the room replaces the first (the secret
    // proves it), and its players go with the first.
    const again = await r.host();
    expect((await host.closed()).code).toBe(1008);
    expect(await a.closed()).toEqual({ code: 1001, reason: "host away" });
    const b = await r.player();
    b.ws.send(frame(1, 2));
    expect(await again.frame()).toEqual(frame(1, 2));
    again.ws.close(1000, "");
    expect(await b.closed()).toEqual({ code: 1001, reason: "host away" });
    expect(await refused(`/v1/table/${r.id}`)).toEqual([503, "host away", null]);

    // No fields and no stored keys; only the age alarm.
    await runInDurableObject(r.stub(), async (instance: Room, state) => {
      expect(Object.keys(instance).sort()).toEqual(["ctx", "env"]);
      expect((await state.storage.list()).size).toBe(0);
    });
  });

  it("routes after hibernation", async () => {
    const r = await room();
    const host = await r.host();
    const a = await r.player();
    a.ws.send(frame(1, 1));
    await host.frame();
    await evictDurableObject(r.stub());
    a.ws.send(frame(4, 1, 1));
    expect(await host.frame()).toEqual(frame(4, 1, 1));
    host.ws.send(frame(4, 1, 2));
    expect(await a.frame()).toEqual(frame(4, 1, 2));
    // A used id is still refused.
    const dup = await r.player();
    dup.ws.send(frame(1, 1));
    expect((await dup.closed()).code).toBe(1008);
    host.ws.close(1000, "");
    expect((await a.closed()).code).toBe(1001);
  });

  it("routes frames by channel id", async () => {
    const r = await room();
    const m = await r.host();
    const a = await r.player();
    const hello = frame(1, 1, 9);
    a.ws.send(hello);
    expect(await m.frame()).toEqual(hello);
    const reply = frame(2, 1, 7);
    m.ws.send(frame(4, 2, 1)); // no such channel: dropped
    m.ws.send(frame(5, 1, 1)); // another kind: dropped
    m.ws.send(reply);
    expect(await a.frame()).toEqual(reply);
    m.ws.send(frame(3, 1, 3));
    expect(await a.frame()).toEqual(frame(3, 1, 3));
    a.ws.send(frame(4, 1, 8));
    expect(await m.frame()).toEqual(frame(4, 1, 8));
    // A frame of another channel closes the device socket.
    a.ws.send(frame(4, 3, 1));
    expect((await a.closed()).code).toBe(1008);
    expect(await m.frame()).toEqual(end(1));

    const b = await r.player();
    b.ws.send(frame(4, 4, 1));
    expect((await b.closed()).code).toBe(1008);

    const c = await r.player();
    c.ws.send(frame(1, 5));
    await m.frame();
    const dup = await r.player();
    dup.ws.send(frame(1, 5));
    expect((await dup.closed()).code).toBe(1008);
    m.ws.send(end(5));
    expect((await c.closed()).code).toBe(1000);
    expect(await m.frame()).toEqual(end(5));

    const e = await r.player();
    e.ws.send(frame(1, 6));
    expect((await m.frame())[2]).toBe(6);
    m.ws.close(1000, "");
    expect(await e.closed()).toEqual(AWAY);
  });

  it("checks every frame", async () => {
    const r = await room();
    const m = await r.host();
    const text = await r.player();
    text.ws.send(frame(1, 1));
    await m.frame();
    text.ws.send("hello");
    expect((await text.closed()).code).toBe(1003);
    expect(await m.frame()).toEqual(end(1));

    const big = await r.player();
    big.ws.send(frame(1, 2));
    await m.frame();
    big.ws.send(new Uint8Array(MAX_FRAME + 1));
    expect((await big.closed()).code).toBe(1009);
    expect(await m.frame()).toEqual(end(2));

    // A frame of the full size passes.
    const full = await r.player();
    full.ws.send(frame(1, 3));
    await m.frame();
    const largest = frame(4, 3, ...new Uint8Array(MAX_FRAME - 18));
    full.ws.send(largest);
    expect(await m.frame()).toEqual(largest);

    for (const bad of [new Uint8Array(17), Uint8Array.of(2, ...frame(1, 4).subarray(1))]) {
      const d = await r.player();
      d.ws.send(bad);
      expect((await d.closed()).code).toBe(1008);
    }

    // The Mac's text frame ends its socket and its devices.
    m.ws.send("hello");
    expect((await m.closed()).code).toBe(1003);
    expect(await full.closed()).toEqual(AWAY);
    expect(await refused(`/v1/table/${r.id}`)).toEqual([503, "host away", null]);
  });

  it("refuses the host's bad frames", async () => {
    for (const [bad, code] of [
      [new Uint8Array(17), 1008],
      [new Uint8Array(MAX_FRAME + 1), 1009],
    ] as const) {
      const r = await room();
    const m = await r.host();
      const d = await r.player();
      m.ws.send(bad);
      expect((await m.closed()).code).toBe(code);
      expect(await d.closed()).toEqual(AWAY);
    }
  });

  it("counts sockets that never answer Close", async () => {
    const r = await room();
    const host = await r.host();
    const held: WebSocket[] = [];
    for (let i = 0; i < ROOM_MAX_PLAYERS; i++) {
      const resp = await dial(`/v1/table/${r.id}`);
      expect(resp.status).toBe(101);
      // Not accepted: the client never reads the relay's Close.
      held.push(resp.webSocket!);
      await runInDurableObject(r.stub(), async (instance: Room, state) => {
        const d = state.getWebSockets().find((ws) => {
          const s = ws.deserializeAttachment();
          return s?.role === "device" && !s.done;
        })!;
        await instance.webSocketMessage(d, "bad");
      });
    }
    expect(await refused(`/v1/table/${r.id}`)).toEqual([503, "room full", "5"]);
    // Once the peers answer, the places free.
    for (const ws of held) {
      ws.accept();
      ws.close(1000, "");
    }
    await waitFor(async () => (await refused(`/v1/table/${r.id}`))[0] === 101);
    host.ws.close(1000, "");
  });

  it("caps the players of a room", async () => {
    const r = await room();
    const host = await r.host();
    const players = [];
    for (let i = 0; i < ROOM_MAX_PLAYERS; i++) players.push(await r.player());
    expect(await refused(`/v1/table/${r.id}`)).toEqual([503, "room full", "5"]);
    host.ws.close(1000, "");
    for (const p of players) expect((await p.closed()).code).toBe(1001);
  });

  it("closes a socket over its frame rate", async () => {
    const r = await room();
    const host = await r.host();
    const a = await r.player();
    a.ws.send(frame(1, 1));
    await host.frame();
    // About the burst passes: the runtime's clock moves a little between
    // events, which refills a few frames.
    const sent = 2 * PLAYER_BURST;
    for (let i = 0; i < sent; i++) a.ws.send(frame(4, 1, i & 0xff));
    expect(await a.closed()).toEqual({ code: 1008, reason: "frame rate limit" });
    let got = 0;
    for (;;) {
      const f = await host.frame();
      if (f[1] === 0x80) break;
      got++;
    }
    expect(got).toBeLessThan(sent);
    expect(got).toBeGreaterThanOrEqual(PLAYER_BURST - 1);
    host.ws.close(1000, "");
  });

  it("closes a silent room at its age by its alarm", async () => {
    const r = await room();
    const host = await r.host();
    const a = await r.player();
    a.ws.send(frame(1, 1));
    await host.frame();
    // Too early: the alarm sets itself again.
    expect(await runDurableObjectAlarm(r.stub())).toBe(true);
    await runInDurableObject(r.stub(), async (_: Room, state) => {
      expect(await state.storage.getAlarm()).toBeGreaterThan(Date.now() + MAX_SOCKET_AGE_MS - 60_000);
      for (const ws of state.getWebSockets("mac")) ws.serializeAttachment({ ...ws.deserializeAttachment(), opened: Date.now() - MAX_SOCKET_AGE_MS });
    });
    expect(await runDurableObjectAlarm(r.stub())).toBe(true);
    expect(await host.closed()).toEqual({ code: 1000, reason: "socket age limit" });
    expect(await a.closed()).toEqual({ code: 1001, reason: "host away" });
    // The host opens the room again.
    const again = await r.host();
    again.ws.close(1000, "");
  });

  it("counts an address's open rooms until their sockets close", async () => {
    const address = nextAddress();
    const counter = env.ADDRESS.get(env.ADDRESS.idFromName(address));
    const leases = () =>
      runInDurableObject(counter, (_: Address, state) => state.storage.sql.exec<{ n: number }>("SELECT count(*) AS n FROM leases").one().n);
    const now = Date.now();
    // Earlier opens, outside the minute: ROOMS_PER_ADDRESS - 1 live leases.
    for (let i = 0; i < ROOMS_PER_ADDRESS - 1; i++) expect(await counter.open(`old-${i}`, now - 3_600_000 + i * 2000)).toBeNull();
    const r = await room(address);
    const host = await r.host();
    expect(await leases()).toBe(ROOMS_PER_ADDRESS);
    const s = await room(address);
    expect(await refused(`/v1/table/${s.id}/host`, { Authorization: `Bearer ${s.secret}`, "CF-Connecting-IP": address })).toEqual([
      429,
      "too many open rooms from this address",
      "60",
    ]);
    // The silent room ages out; its lease goes back; a new room opens.
    await runInDurableObject(r.stub(), (_: Room, state) => {
      for (const ws of state.getWebSockets("mac")) ws.serializeAttachment({ ...ws.deserializeAttachment(), opened: Date.now() - MAX_SOCKET_AGE_MS });
    });
    await runDurableObjectAlarm(r.stub());
    expect((await host.closed()).code).toBe(1000);
    await waitFor(async () => (await leases()) === ROOMS_PER_ADDRESS - 1);
    const next = await s.host();
    expect(await leases()).toBe(ROOMS_PER_ADDRESS);
    // A socket that closes gives its lease back too.
    next.ws.close(1000, "");
    await waitFor(async () => (await leases()) === ROOMS_PER_ADDRESS - 1);
    // Leases older than the age and its grace are of closed sockets.
    expect(await counter.open("late", now + MAX_SOCKET_AGE_MS + 6 * 60_000)).toBeNull();
    expect(await leases()).toBe(1);
    await runInDurableObject(counter, async (instance: Address, state) => {
      expect(await state.storage.getAlarm()).not.toBeNull();
      await instance.close("late");
      await instance.alarm();
      expect(state.storage.sql.exec("SELECT name FROM sqlite_master WHERE type='table' AND name='leases'").toArray()).toEqual([]);
    });
  });

  it("limits room opens per minute per client address", async () => {
    // The clock stands: the opens stay inside one minute, however slow each is.
    const clock = standingClock();
    const address = nextAddress();
    const r = await room(address);
    const counter = env.ADDRESS.get(env.ADDRESS.idFromName(address));
    const opens = await Promise.all(Array.from({ length: OPENS_PER_MINUTE - 1 }, (_, i) => counter.open(`open-${i}`, clock.now())));
    expect(opens.every((o) => o === null)).toBe(true);
    await r.host();
    expect(await refused(`/v1/table/${r.id}/host`, { Authorization: `Bearer ${r.secret}`, "CF-Connecting-IP": address })).toEqual([
      429,
      "too many room opens from this address",
      "60",
    ]);
    // Another address is not limited.
    const other = await open(`/v1/table/${r.id}/host`, { Authorization: `Bearer ${r.secret}`, "CF-Connecting-IP": nextAddress() });
    other.ws.close(1000, "");
    // A minute later the opens are out of the count (their leases are not).
    clock.pass(60_000);
    (await r.host()).ws.close(1000, "");
  });

  it("counts an IPv6 client by its /64", () => {
    expect(addressKey("2001:db8:1:2:3:4:5:6")).toBe("2001:db8:1:2::/64");
    expect(addressKey("2001:db8:1:2::9")).toBe("2001:db8:1:2::/64");
    expect(addressKey("2001:db8::1")).toBe("2001:db8:0:0::/64");
    expect(addressKey("2001:0db8:0001:0002::9")).toBe("2001:db8:1:2::/64");
    expect(addressKey("203.0.113.7")).toBe("203.0.113.7");
    expect(addressKey(null)).toBe("unknown");
  });
});

async function waitFor(ok: () => Promise<boolean>) {
  const deadline = Date.now() + 3000;
  while (!(await ok())) {
    if (Date.now() > deadline) throw new Error("timed out");
    await new Promise((r) => setTimeout(r, 20));
  }
}
