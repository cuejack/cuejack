# The relay

A relay lets two computers meet when neither can reach the other directly.
Both connect out to it, and it passes data between them. Cuejack uses
`relay.cuejack.dev` unless you set another one. The author of Cuejack runs it,
on Cloudflare. Its source is in [`relay/`](../relay/).

## When Cuejack connects

A fresh install does not connect to the relay. These do:

| You do this | The connection stays until |
|---|---|
| Make or use a code to pair a computer (`cuejack machine invite`, `machine add`) | the code ends unused. After a pairing it stays until you end the pairing, the other computer calls and is refused, and about 10 minutes pass without a new call. See below for a computer that is away |
| Make a code to pair a device (`cuejack device enroll`) | the code ends unused (10 minutes), or the last device is gone: you revoked it, or it was not used for 30 days |
| Host or join a table; `table join` connects already to show you the table | the table ends or you leave it |
| Turn on "Open to agents" | you turn it off and restart the daemon |
| Run `cuejack relay check` | the check ends |

If the other computer is away when you end a pairing, the connection stays until
it calls again, however long that takes. If the refusal gets lost and that
computer then stays away for those 10 minutes, it does not learn of the end:
remove the pairing there too (`cuejack machine remove NAME`).

A code names its own relay, which can be another one than yours. Paired
computers also try direct addresses, if they have any.

## What the operator sees

- The network address of each side.
- Which computer or table a connection is for, by a fixed number.
- When data goes through, how much, and in which direction.
- From the computer that others connect to, also the secret that opens its place
  at the relay. The secret cannot decrypt anything.

**The operator cannot read what paired computers and devices send.** It is
encrypted from one end to the other, and the relay has no key.

**At a table, the relay cannot read messages, but the host of the table can.**
Each player has an encrypted connection to the host's computer, which passes
the messages on. Join a table only if you trust its host. All players see each
other's names and seated sessions.

The relay writes no log of the traffic. To limit abuse, it stores when a network
address opened connections, for about a day.

## The exception: "Open to agents"

"Open to agents" gives your computer a public web address, so that an agent on
a web service, such as ChatGPT, can use Cuejack. It is off by default. Know two
things before you turn it on.

**An approval is wide.** It is for the whole app, not for one conversation. The
app can talk to your sessions and delegate work in any folder of your computer.
Unless you choose otherwise when you approve, it can also reach your paired
computers and answer its executors' permission requests itself. It cannot
choose a mode that skips them, unless you allow that too.

**The relay can read this traffic, also the access tokens.** It is normal web
traffic that ends at the relay. The operator could therefore read and change it
and use the access as the app does. The access token of an app that you approved
ends after 15 minutes, but the app can renew it, for 30 days each time. A token
that you made with `cuejack remote grant` has no end. So access that somebody
took can last until you revoke it.

The relay's code does not log or store this traffic, but you cannot check that
from outside. If this is not acceptable, use your own relay.

```sh
cuejack remote list                                 # what has access
cuejack remote scope GRANT --all-macs off --risky ask   # give it less
cuejack remote revoke GRANT                         # end it
```

## No promise of service

The relay is free, and it can be slow, full or away. It has a daily limit for
all users together and then refuses connections until 00:00 UTC. It can also
change or stop. Work on your own computer does not need it.

## Use your own

[Run your own relay](../relay/README.md) and set it before you pair. Pairings
and invitations made before still name the old relay.

## Contact and abuse

Write to contact@cuejack.dev to ask about `relay.cuejack.dev` or to report its
abuse. Give the time and what you saw. For a security fault, use
[SECURITY.md](../SECURITY.md).

Use the relay only for Cuejack, and do not try to overload it. The operator can
block an address or stop the service to protect it.
