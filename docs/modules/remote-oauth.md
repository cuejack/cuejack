# Connected agents: OAuth consent

## Purpose

How an agent outside this Mac gets a grant by itself (decision "2026-10-29
— Cloud agents use Cuejack fully", with "Scope, corrected" and "One
feature"). The daemon is the OAuth 2.1 authorization server of its own MCP
endpoint,
reached at the public base `https://<relay host>/o/<id>` of the ingress
(remote.R9 to remote.R11): the resource is the base + `/mcp`, the issuer
is the base. One owner approval is one `app` grant (remote.R4), the same
record as a token made with `cuejack remote grant`: a connected agent is
one concept, whichever way its credential came. Its scope (Use all my
Macs, Risky steps) is enforced in the service (service-grants.md).
Standard library only. Split from remote.md; the endpoint itself is
there.

## Rules

- remote.R13: Metadata. `GET /.well-known/oauth-protected-resource/mcp`
  (RFC 9728 §3.1: the ingress maps the root form
  `/.well-known/oauth-protected-resource/o/<id>/mcp` to it) and
  `/.well-known/oauth-protected-resource` answer the resource, the base
  as its only authorization server, bearer in the header only.
  `/.well-known/oauth-authorization-server` and
  `/.well-known/openid-configuration` (the path-suffix issuer of RFC 8414
  §3.1) answer the issuer, the authorize, token and registration
  endpoints, `code` only, PKCE `S256` only, client authentication `none`
  only, `client_id_metadata_document_supported` and
  `authorization_response_iss_parameter_supported`. Beside these, `/mcp`
  (remote.R2) and the three endpoints, every path is 404. Test: `TestMetadata`.
- remote.R14: Clients are public: no secret, PKCE instead. A Client ID
  Metadata Document's client_id is its https URL with a path; the
  document must name the same client_id, 1 to 8 redirect addresses, and
  a `token_endpoint_auth_method` that is absent or `none`, or a
  `token_endpoint_auth_methods_supported` that lists `none` (the client
  then uses `none`, all this server advertises; ChatGPT's document does
  this). Registration (RFC 7591, `POST /register`)
  is open, as that RFC allows: the client_id it returns (`cjd_`) holds
  the registration itself (name and redirect addresses), so nothing is
  stored; a secret method asked for is answered as `none`. A redirect
  address is absolute, without a fragment, https, or http to a loopback
  host. The display name is one line of at most 80 bytes; without one,
  the host. A redirect address asked for must be a registered one, the
  same string, with one exception: a program on the browser's computer
  takes a free port each time, so an `http` address on `localhost`,
  `127.0.0.1` or `[::1]` matches at any port when all else is equal (host
  as written, path, query; no user info, no fragment; RFC 9700 §4.1.3).
  Another program on that computer could take the port: PKCE (remote.R16,
  remote.R19) makes the code useless to it. Tests: `TestDCRFlow`,
  `TestCIMDFlow`, `TestLoopbackRedirect`.
- remote.R15: A metadata document is fetched with these checks: https only, no
  redirect, at most 64 KiB within 5 s, at most 4 fetches at once, and the TLS
  name the URL's host.
  Before any connection, in every mode, a URL host that is not ASCII is
  refused (net/http maps it with IDNA later, so a Unicode spelling could
  become a local name; real client ids are ASCII). The host is then
  normalized once
  (lower case, one trailing dot removed) and refused when it is a literal
  address that is not public unicast (`safehttp.Public`: no
  loopback, private, link-local, multicast, CGNAT, documentation,
  benchmark, NAT64, 6to4 or reserved range; an IPv4-mapped address as its
  IPv4) or a name local by form (`localhost`, a single label, a
  `.localhost`, `.local`, `.internal`, `.localdomain`, `.lan` or
  `.home.arpa` suffix, or a last label that does not start with a letter,
  such as `127.1`). With an environment proxy (`HTTPS_PROXY`,
  `NO_PROXY` honored) the fetch goes through it, the proxy may be on
  loopback, and the proxy resolves the name. Without one, each
  connection's address is checked when it is made (after DNS) to be
  public unicast or in 198.18.0.0/15: that range is the fake-IP pool of a
  local TUN proxy (Clash, sing-box), never a real host; the proxy
  connects to the real name. A document is kept for 10 minutes. Tests:
  `TestPublic`, `TestSafeFetchRefusesLoopback`, `TestSafeFetchProxy`.
- remote.R16: `GET /authorize`. An unknown client or a redirect address
  it did not register gets an error page and is never redirected to.
  Then, sent back to the client with `error`, `state` and `iss`
  (RFC 9207): `response_type` other than `code`; no PKCE or a method
  other than `S256`; a `resource` (RFC 8707) other than this resource
  (`invalid_target`). Nothing refused reaches the owner. A request that
  passes becomes a connection request; at most 8 wait at once (429
  after). PKCE has no exception, so a request without it never makes a
  code. Tests: `TestRequestChecks`, `TestCIMDFlow`, `TestPendingBound`,
  `TestLoopbackRedirect`.
- remote.R17: The consent page: "<client> wants to use your Cuejack", a code of
  six characters
  without 0, 1, I, L or O (`K7Q-49M`), "Waiting for your approval…",
  where to give it (on a Mac the menu bar, elsewhere the command
  `cuejack remote approve CODE`, only for a sign-in that they started; also the iPhone, testenv.R78; Tests:
  `TestApproveIn`), and "This connection passes the relay <relay host> (run
  by <operator>). It can see the requests. Your computer issues and checks every key." The
  operator is named only when known. It says where the answer goes: the
  redirect address's host, or for any loopback one, also where remote.R14
  allows no other port, "a program on this
  computer (localhost:PORT)", that any program can take the client's name,
  and to approve only a sign-in started here. The page needs no cookie and
  no script (the relay serves every owner's pages sandboxed on one origin):
  it reloads itself every 2 s at `?request=<id>`, 128 random bits (the relay
  forwards the page and its query, so it sees them too). Approved: the browser
  goes back to the client with `code`, `state` and `iss`. Denied: "Denied", with a link back carrying
  `access_denied`. Not answered within 10 minutes, or unknown after a
  daemon restart (requests live in memory): "This request expired".
  A reload while the Mac's ingress socket is away gets the relay's page
  that keeps reloading (relay.R79).
  Tests: `TestDCRFlow`, `TestDeniedAndExpired`, `TestCIMDFlow`,
  `TestLoopbackRedirect`.
- remote.R18: The owner answers by the code. The status lists the
  waiting requests (`connections`: code, client, client host (the host
  the answer goes to, not the metadata document's; each owner view calls
  it "Answer to"), created, expires;
  oldest first; not on another machine's view) and its revision
  moves with them. The owner socket's `GET /v1/connections` and
  `POST /v1/connections/{code}/decide` (`approve`, `allMacs`, `risky`),
  `cuejack remote connections|approve CODE [--all-macs] [--risky]|deny
  CODE` (cli.R77), the RC call `connection.decide` (rc.R98), the menu
  bar and the app answer it; the code matches without case or dash. Only
  a waiting request is answered, once; the agent socket is refused.
  Approval records the scope chosen (default all Macs and Let its agents
  decide; decisions "Risky steps, final", "Use all my Macs default").
  Tests: `TestDCRFlow`, `TestLoopbackRedirect`, `TestNounVerbCommands`,
  `TestAgentSocketRejectsOwnerOnlyOperations`, `TestConnectionCalls`.
- remote.R19: `POST /token`, `authorization_code`: the code is 256 random
  bits, good once and for 1 minute, for its client, the redirect address
  of its authorization request (port included) and the verifier of its S256
  challenge; any other use (a replay, a wrong verifier) is
  `invalid_grant` and spends it. Redemption records the grant (name: the
  client's; its client id, this resource, the approved scope, the first
  refresh token's hash and expiry) and answers an
  access token (`cja_`, 15 minutes) and a refresh token (`cjr_`, 30 days).
  Answers carry `Cache-Control: no-store`. Tests: `TestDCRFlow`,
  `TestLoopbackRedirect`.
- remote.R20: `refresh_token` rotates: in one ledger transaction the
  token presented, for its client and this resource, unexpired, is spent
  and a new one recorded; a spent, unknown or expired token, another
  client, another resource or a revoked grant is `invalid_grant`. A
  reply lost after the rotation leaves the client without a token: it
  connects again (a limit, not a retry). Tests: `TestDCRFlow`,
  `TestWrongAudience`.
- remote.R21: The audience. Access tokens live in the memory of the
  server of one resource: another base (a new relay or id) or a daemon
  restart ends them, and the client refreshes. A refresh token is bound
  to the resource in the ledger, so after the base changes the client
  consents again. A resource named at `/authorize` or `/token` must be
  this one. Tests: `TestWrongAudience`, `TestRequestChecks`.
- remote.R22: The resource takes an access token whose grant is active
  (checked at each request, its use recorded at most once a minute), or
  a `cjk_` token (remote.R4); a refresh token is never an access token.
  Revocation (remote.R7) ends both tokens. A 401 names the resource's
  metadata (`WWW-Authenticate: Bearer resource_metadata="…"`,
  RFC 9728 §5.1). Tests: `TestDCRFlow`, `TestResourceMetadataChallenge`.
- remote.R23: One kind of connected agent. Every `app` grant, made by
  consent or by `cuejack remote grant`, has the same scope (`all_macs`,
  `risky`; default on and `agents`), the same list (`remote list`,
  Settings › Connected agents), the same scope change (`remote scope GRANT
  --all-macs on|off --risky ask|agents|never`, `POST
  /v1/grants/{id}/scope`, RC `grant.scope`) and the same revoke. A scope
  change is the owner's, applies from the grant's next call, and is
  refused for a revoked grant. `machine` grants (federation) have no such
  scope and keep their behavior. Tests: `TestUseAllMyMacs`,
  `TestGrantScopeDefaults`, `TestMachineGrantUnaffected`,
  `TestNounVerbCommands`, `TestConnectionCalls`.
- remote.R24: Version. The endpoint serves MCP 2026-07-28 only
  (remote.R2); the version check stays the one switch where a legacy
  version can be added later. Untested beyond remote.R2. Test:
  `TestPublicRouteEndToEnd`.

## Code map

- `internal/oauth/oauth.go`: the server, its metadata routes, its token
  check (`mcp.Tokens`); `clients.go`: registration, metadata documents
  and `SafeFetch` (its checks are `internal/safehttp`'s, remote.R33); `authorize.go`: the request checks and the consent
  page; `token.go`: codes, PKCE, tokens and rotation.
- `internal/service/connections.go`: the connection requests (memory
  only) and the owner's answer.
- `internal/service/grants.go` and `internal/task/grants.go`: consent
  grants, rotation and scope (remote.md owns the rest).
- `internal/rc/connections.go`: the RC calls (rc-connections.md).
- `oauth.Ingress` is the public route's handler (remote.R9): the server
  for the ingress's base and the endpoint behind it; the composition root
  (`internal/cli/admin.go`) gives it to the daemon, naming the default
  relay's operator (`task.DefaultRelayOperator`).
