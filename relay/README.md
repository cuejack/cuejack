# Run your own Cuejack relay

This guide puts a Cuejack relay on your own Cloudflare account. You need no
server and no domain. It takes about ten minutes. What a relay does and sees is
in [docs/relay.md](../docs/relay.md).

The build, a relay on a local computer and the answers in step 4 were checked on
2026-12-24.
**Not proven yet:** the steps that need a Cloudflare account (sign-in, deploy,
custom domain, delete) were not run for this text. They are marked "not run".

## You need

- A [Cloudflare account](https://dash.cloudflare.com/sign-up) with a confirmed
  email address. The free plan is enough, and it asks for no payment card.
- Node.js 22.12 or later, with npm.
- Cuejack on your computer, and its source:

  ```sh
  git clone https://github.com/cuejack/cuejack.git
  cd cuejack/relay
  ```

Take the source of the version that you run. Its tag is a `v` and what
`cuejack --version` prints: `git checkout v27.101.1-beta`. For your own build
from source, check out the commit that the version ends with.

## What it costs

Prices from Cloudflare's pages for
[Workers](https://developers.cloudflare.com/workers/platform/pricing/) and
[Durable Objects](https://developers.cloudflare.com/durable-objects/platform/pricing/),
read on 2026-12-24. Look there again before you pay for anything.

| | Workers Free | Workers Paid |
|---|---|---|
| Price | $0 | from $5 a month |
| Worker requests | 100,000 a day | 10 million a month, then $0.30 a million |
| Durable Object requests | 100,000 a day | 1 million a month, then $0.15 a million |
| Durable Object time | 13,000 GB-s a day | 400,000 GB-s a month, then $12.50 a million |
| At the limit | refused until 00:00 UTC | billed |

CPU time and storage have limits of their own. The relay uses little of both;
Cloudflare's pages have the numbers.

**Stay on Workers Free.** Then the relay cannot cost money: at a limit it
stops until the next day. Cuejack on one computer goes on, and paired
computers that reach each other directly do too.

Two computers and a device are estimated at a few thousand requests a day. An
idle connection costs no time. "Open to agents" uses more: an agent that is
connected all day, one request after the other, uses about 10,800 of the 13,000
GB-s.

A relay is open: a stranger who knows its address can use it, and uses up your
quota. A stranger cannot read your data. The relay limits each network address
([limits](#limits)).

## 1. Check the plan

In the [Cloudflare dashboard](https://dash.cloudflare.com), open **Workers &
Pages**, then **Plans**. The current plan must be **Free**. A new account is on
Free. If the account pays for Workers, the relay's traffic can be billed.
(Not run: the names in the dashboard can differ.)

If this is your first Worker, open **Workers & Pages** once. Cloudflare then
gives your account its `workers.dev` name, `SUBDOMAIN.workers.dev`.

## 2. Install the tools

```sh
npm ci
```

This installs the exact versions in `package-lock.json`, only in this folder.
A warning about "install scripts" can appear. You can ignore it.

Cloudflare's tool `wrangler` sends usage data to Cloudflare by default. To stop
that:

```sh
npx wrangler telemetry disable
```

## 3. Deploy

```sh
npx wrangler login              # not run: opens your browser; allow the access
npx wrangler whoami             # not run: must show the account that you want
npx wrangler deploy --dry-run   # builds, and changes nothing
npx wrangler deploy             # not run: puts the relay on your account
```

The last command prints the address of your relay:
`https://cuejack-relay.SUBDOMAIN.workers.dev`. There is nothing to configure
and no secret to set.

## 4. Check it

Use the address from step 3, with `wss://` in place of `https://`. A new
`workers.dev` name can need a few minutes before it answers.

```sh
cuejack relay check wss://cuejack-relay.SUBDOMAIN.workers.dev
```

The answer must be:

```text
relay wss://cuejack-relay.SUBDOMAIN.workers.dev: ok (the room probe answered 503 host away)
```

"503 host away" is right: the check asks for a room that does not exist. If it
fails, look at the answers one by one:

```sh
BASE=https://cuejack-relay.SUBDOMAIN.workers.dev
ws() { curl -i --http1.1 -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' "$@"; }
curl -i "$BASE/unknown"                      # 404 unknown path
ws "$BASE/v1/table/$(printf %064d 0)"        # 503 host away
ws "$BASE/v1/table/$(printf %064d 0)/host"   # 401 room secret refused
curl -i "$BASE/o/$(printf %064d 0)/mcp"      # 503 the computer is not connected
```

## 5. Use it

On your computer:

```sh
cuejack admin settings --relay-url wss://cuejack-relay.SUBDOMAIN.workers.dev
```

Do this before you pair, because a pairing code names the relay. Paired
computers share this setting. If you already paired computers or devices, pair
them again. While this computer hosts
tables, the change needs `--force`, and the players need new invitations.

"Open to agents" takes the new relay after `cuejack service restart`.

To go back to the public relay: `cuejack admin settings --relay-url default`.

## With your own domain

Some networks block `workers.dev`. If a domain of yours is on Cloudflare, give
the relay a name in it (not run):

```sh
npx wrangler deploy --domain relay.example.dev
cuejack relay check wss://relay.example.dev
cuejack admin settings --relay-url wss://relay.example.dev
```

Name every domain that you want to keep in each such deploy: a domain that you
leave out is detached. A deploy without `--domain` changes no domain.

## Limits

| What | Limit |
|---|---|
| Connections of others to one room | 48 |
| Rooms from one network address | 64 at a time, about 60 new ones a minute |
| Age of a connection | 24 hours, then Cuejack connects again |
| "Open to agents" requests | about 300 a minute from one address, 600 for one computer |
| One such request | 1 MiB, 10 minutes |

A room is one meeting place at the relay. A computer can hold several: for paired
computers, for devices, for each table that it hosts and for "Open to agents". All
computers behind one router count as one address, and so do all in one IPv6 `/64`.
[`src/protocol.ts`](src/protocol.ts) has all limits, also the smaller ones.

## What it stores and logs

The relay writes no log, and `wrangler.jsonc` keeps Cloudflare's Workers logs
off. It stores when a network address opened connections, for about a day. If you
turn logs on for this Worker, they can hold addresses and, for "Open to agents",
more.

As the operator, you could technically read the traffic of "Open to agents",
also the access tokens. You cannot read the rest.

## Update

Take the source of the version that you run now, then deploy again. Stop if one
of the commands fails, or the old relay is deployed again:

```sh
git fetch --tags
git checkout TAG
npm ci
npx wrangler deploy   # not run
```

If you use your own domain and gave it once, this keeps it.

## Remove

```sh
npx wrangler delete   # not run: stops the relay for everyone who uses it
cuejack admin settings --relay-url default
```

## Run it on your computer

For development, without an account:

```sh
npx wrangler dev --ip 127.0.0.1             # in relay/
cuejack relay check ws://127.0.0.1:8787     # in another terminal
```

Cuejack takes an address with `ws://` only on the same computer.
`make relay-test`, in the root of the repository, runs the relay's tests.
