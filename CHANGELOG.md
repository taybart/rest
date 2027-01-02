# Changelog

Release notes from the [GitHub releases](https://github.com/taybart/rest/releases), newest first.

## [v0.15.0](https://github.com/taybart/rest/releases/tag/v0.15.0) - 2027-01-02

### New

- **`log` block in `server`.** `headers = ["User-Agent", "Referer"]` adds
  request headers to each line of the request log, and `static = true` logs
  every request for a file. See "Request log" in doc/SERVER.md.
- **`resolve` in `config`.** `resolve = { "api.example.com" = "10.0.0.5" }`
  connects to another address for a host, like curl's `--resolve`, for requests
  and sockets. The `curl` export has it as `--connect-to`. See "Config/Locals"
  in doc/CLIENT.md.
- **Go functions in scripts.** Go programs that run `.rest` files can add their own
  functions with `restlua.LuaFuncs("app.db", ...)`, and scripts use them with
  `require('app.db')`. See "Go functions" in doc/SERVER.md, and
  doc/GROWING.md for when to do that, with an example.
- **`<Loading>` and `<Errored>` in pages.** A page that waits for a request is
  shown right away, with a fallback for the slow part, which is sent once it's
  ready. `<Errored>` shows a fallback if it fails. See "Slow pages" in
  doc/PAGES.md.
- **`rest.request_async`.** Like `rest.request`, but it returns a handle right away
  (`handle:await()` returns the response), so scripts can run several requests at
  once. Identical `GET`s that run at the same time, also for different visitors,
  are sent once. See "Fetching data" in doc/PAGES.md.
- **`stale` in handlers with `cache`.** `stale = "24h"` shows an expired page for
  that long, and replaces its content once a new one is ready, without a reload.
  If that fails, the old one stays. See "Caching pages" in doc/PAGES.md.
- **`--version`** prints the version, and the commit it was built from.
- **`max_body` in `server`.** Request bodies over it (default `"10MB"`) get a
  `413`. There was no limit, so one request could use all of the memory. See
  "Limits" in doc/SERVER.md.
- **`max_renders` in `server`.** How many requests can run lua at once, others wait
  up to 5 seconds, then get a `503`. No limit by default. See "Limits" in doc/SERVER.md.
- **`cache_query` in handlers with `cache`.** The only query params the handler uses
  (`[]` for none), so made up ones (`?x=1`) don't render the page again. See
  "Caching pages" in doc/PAGES.md.
- **`listing` in `server`**, and `--listing`: lists the files of folders without an
  `index.html`, which was the default.

### Breaking changes

- **`directory` doesn't serve dotfiles** (ex. `.env`, `.git/`), except in
  `/.well-known/`. See "Hidden files" in doc/SERVER.md.
- **A folder without an `index.html` is a `404`**, not a list of its files.
  `listing = true` or `--listing` brings the list back.
- **Request bodies over 10MB get a `413`.** Set `max_body` in `server` for bigger
  uploads.

### Changed

- The `-e systemd` unit logs with the site's name instead of `rest`
  (`SyslogIdentifier=%i`). Export and install it again to get that.
- When a visitor leaves before a `GET` is done, what its script waits for (ex.
  `rest.request`) is stopped. With `cache`, 5 seconds later.
- `insecure_no_verify_tls` requests use `HTTP_PROXY`/`HTTPS_PROXY` and HTTP/2,
  like other requests do.
- Requests for files (`directory`, corvid) that fail are logged, ex. a 404.
  They weren't logged at all.
- Files from `directory` are sent with `Cache-Control: no-cache`, not just with
  `--dev`, so browsers check for a newer one instead of using an old one. A
  `Cache-Control` in the server's `response` headers still wins.

### Fixes

- `jwt.verify` and `jwt.is_valid` with a public key and no algorithm accepted
  tokens that anyone could sign, with the public key as an `HS256` secret.
- A `Host` in a request's `headers` is sent. It was ignored, and the url's host
  was sent instead. The `go` export had the same problem.
- `basic_auth` works with a password that has a `:` in it. It was a "malformed
  basic auth" error, only the exports accepted it.
- A table that contains itself (`t.t = t`) is an error in `kv.set`, `jwt.sign`, and what
  an `after` hook returns, and `copy` returns `false` for one. It crashed `rest`,
  including a running server.

## [v0.14.0](https://github.com/taybart/rest/releases/tag/v0.14.0) - 2026-12-24

### New

- **`ctx` is the one way to share values.** It replaces `exports` (client) and
  the server's separate `rest.ctx`: scripts set `rest.ctx.token`, and requests
  read it with `ctx.token`, or `ctx::try("id", 1)` for optional values. It
  lasts for the whole run on a client (a file, a test, or a `cli`), and for one
  request on a server, where middleware, the handler, and the blocks it runs
  with `rest.request` share it. `test` blocks take `ctx = { ... }`. The old
  names still work: `rest.exports` is the same table, `exports.token` the same
  value, and `exports::try` warns (like `try_exports`). See "ctx" in
  doc/CLIENT.md.
- **Websocket handlers.** `ws` on a handler can be a script (`ws = true` still
  echoes) that returns `open`, `message`, and `close` callbacks, or a response
  table to refuse the connection. The connection has `ws:send`,
  `ws:subscribe(topic)`, `ws:unsubscribe(topic)`, and `ws:close`.
- **`rest.ws.publish(topic, message)`** sends a string, table (as json), or
  markup element (as html) to every connection subscribed to a topic, from any
  of the server's scripts, and returns how many that was. See "Websockets" in
  doc/SERVER.md.
- **`rest.socket()` in a `cli`** connects to the file's `socket` block (or a
  url) and returns the socket: `ws:send(payload)` sends a string or table (as
  json), `ws:run(entry)` a playbook entry (`ws:run()` the run order),
  `ws:recv([timeout])` returns the next message, and `ws:close()`. With
  `print = true`, messages are printed as they arrive instead. See "Sockets in
  a cli" in doc/CLIENT.md.
- **Jobs.** `job "name" { every = "1m", fn = ... }` in a `server` block runs a
  script when the server starts, and then on an interval (once, without
  `every`). A job never overlaps itself, `timeout` (default: `every`) stops a
  run that's stuck, and errors are logged. See "Jobs" in doc/SERVER.md.
- **`timeout` on requests**, and in `config` for all of them. It covers the
  whole response, with its body, and `rest.request` returns `nil, err`. There's
  no limit by default, like before.
- **`sleep` works in every script**, not just a `cli`, and takes fractions
  (`sleep(0.5)`, which didn't wait at all) and durations (`sleep("500ms")`).
- **A server in one file.** `rest -f server.rest -e roost` packs a server, and the
  files it uses, into `server.roost`, which runs with `rest -s -f server.roost` or
  `./server.roost`. Nothing is unpacked: its files are read from memory, and what
  it writes (ex. a sqlite database) goes where it's started. Files it can't
  tell are used go in `pack { include = [...] }`, and `--list` prints what's in
  one. See "One file" in doc/SERVER.md.
- **Encrypted env vars in a packed server.** `pack { env = ".env.prod", recipients
  = ["age1..."] }` packs them encrypted with age, and `REST_AGE_KEY` opens them
  where it runs. `password = true` makes a password work too, and
  `-e key` gets the key from the password. See "One file" in
  doc/SERVER.md.
- **`corvid = true`** in a `server` block serves the corvid js library, which is
  built into rest, and adds an import map to pages, so scripts can import
  `@taybart/corvid` and its modules (ex. `@taybart/corvid/qr`). Packed servers
  keep the version they were packed with, and static exports include it. See "Corvid" in doc/SERVER.md.

### Breaking changes

- **`restlua.Requester` takes a context** as its first argument, and
  `Request.RunAfterHookReturns` too (go api only).
- **`rest.exports` isn't kept between a page's actions, or a `stateful`
  handler's requests.** It's `rest.ctx` now, which is new for every request.
  Keep the value in a local and pass it (`rest.request('items', { token =
  token })`), or set it in middleware, which runs for actions too.
- **`rest.ctx` and `rest.exports` are the same table on servers.** An `after`
  hook that sets a value replaces one with the same name that middleware set
  in `rest.ctx`.
- **An error in a server's `setup` stops it from starting**, and fails
  `-e static`. It was only logged, and the server ran without what `setup`
  didn't get to. `--dev` still only logs it. In the go api, `Serve` returns it
  (and `SetupErr`, for servers that are run through their `Router`).

### Fixes

- **`ws = true` handlers run their `middleware` and `expect`.** They were
  skipped, so auth middleware on one did nothing.
- **A table that contains itself** is an error when it's passed to a request
  block, instead of crashing rest.
- **`spa` servers send files that are asked for with a query** (ex. `app.js?v=2`).
  They got `index.html`.
- **The `socket` block's `headers` are sent.** They were ignored. Each is a
  `"Name: value"` string.
- **`rest -S <entry>` and the socket REPL work without a `run` order.** They
  crashed.

## [v0.13.2](https://github.com/taybart/rest/releases/tag/v0.13.2) - 2026-12-14

### New

- **Static sites.** `rest -f . -e static` exports a server block's pages (and
  its `directory`) to `dist/` (or `--out`, or `export { out }`), requesting
  each `GET` handler through the server's router. Handlers with path params
  list their pages with `export = [...]`, and `export = false` leaves one out.
  `export { base_url }` makes `rest.req.url` the site's real url in the export.
  See "Static sites" in doc/SERVER.md.
- **`sqlite` in scripts.** `sqlite.open(path)` gives a database with
  `db:exec`, `db:query`, `db:row`, and `db:tx(fn)`, with positional (`?`) or
  named (`:name`) params. Databases are shared by path across a server's
  requests and use WAL mode. Pure go (modernc.org/sqlite), so builds stay
  `CGO_ENABLED=0`; not available in the wasm build. See "SQLite" in
  doc/CLIENT.md.
- **Global library.** Imports starting with `lib:` (`"lib:work/auth"`) are
  looked up in `REST_LIB` (a `:` separated list) then
  `~/.config/rest/lib` (or `$XDG_CONFIG_HOME/rest/lib`), `.rest` optional.
  See "Global library" in doc/CLIENT.md.
- **Import aliases.** `imports` entries can be `{ alias = "path" }`, the
  alias is used as the namespace (`alias::label`), even with
  `namespace_imports = false`.
- **`imports.<namespace>.<name>`** reads an import's own locals, the value it
  defines whatever the importing file sets in `locals`, e.g.
  `locals { url = imports.base.prod_url }`.
- **Scripts from locals keep their language.** `after = [lib.expected,
  imports.base.hook]` runs as midnight when `hook` is a `<<MN` heredoc,
  wherever it's defined.
- **`--proxy <target>`** proxies a `-s` server to `host:port` (http
  assumed) or a full url, e.g. `rest -s --tailscale -a :13001 --proxy
  localhost:13000`. Can't be used with `--dir` or `--response`.
- **`rest --new <dir>`** makes a new static site: midnight pages, a layout, a
  `Meta` component, `dev.sh`, and a `Makefile` (`make dev`, `make build`).

### Breaking changes

- **Two imports with the same namespace are an error.** `./work/auth.rest`
  and `./personal/auth.rest` used to both become `auth::`, alias one with
  `{ name = "path" }`.
- **A script can't mix lua and midnight parts.** `after = [<<LUA ..., <<MN
  ...]` used to run all of it as the first part's language.

### Fixes

- **Dev mode restarts for a changed rest file anywhere in a batch.** A rest
  file (or import, or `read()` file) after a file that isn't css under the
  `directory` used to only reload pages, so the old handlers kept running.
- **Dev mode ignores the static export's output dir**, so an export doesn't
  reload pages.
- **`quiet = true` also quiets the "registering handler" lines.**

## [v0.13.0](https://github.com/taybart/rest/releases/tag/v0.13.0) - 2026-11-26

### Behaviour changes

- **`fail()` stops the script.** In `after` hooks and server scripts, the code
  after `fail(msg)` used to keep running (hence `return fail(...)`). Now it
  stops right there. `return fail(...)` still works. `fail` is a lua error now,
  so `pcall` / `catch` can catch it.
- **`cond ? a : b` only evaluates the branch it picks.** HCL used to evaluate
  both (any errors from the other one were dropped). The two branches are no
  longer converted to a common type: `x ? 1 : "a"` is the number `1`, not
  `"1"`.
- **`env("KEY", default)` only evaluates the default when `KEY` is unset or
  empty.**
- **`-h` / `--help` on a file with a `cli` block print its usage and flags,
  and `fn` doesn't run.** Before, with `no_flags = true` and no flags, `--help`
  was swallowed and `fn` ran with no arguments.
- **Server flags with `-f` are an error.** `rest -s -f site.rest --addr ...`
  used to ignore the flag. The file's `server` block has a setting for each.
- **`/__quit__` is `POST` only, and only on a bare mock server** (ex. `rest -s`).
  A server with handlers, a `directory`, or a `proxy` doesn't have it.
- **The old `_` function names warn:** `json_enc`/`json_dec`, `b64_enc`/`b64_dec`,
  `jwt_sign`/`jwt_enc`/`jwt_dec` are now `json::enc`, `b64::dec`, `jwt::sign`,
  `jwt::dec`, ... (`try_exports` is `exports::try`). They still work.
- **The `pages` Go package moved to midnight.** Go apps that serve pages import
  it from midnight now. The `.rest` side is unchanged.

### Client

- **`test` blocks:** run requests by label in order, with `cleanup` steps that
  run even when a step fails. `rest -f FILE -T` runs every test, `-T NAME` one.
  Each test gets fresh exports and cookies. `--list` lists them too.
- **`op::read("op://vault/item/field" [, account])`** reads a secret from
  1Password with the `op` CLI. It's cached in memory for the run, never on disk.
  `env("PASSWORD", op::read(...))` lets an env var override it without calling
  `op`.
- **`lua::enc(value)`**: an HCL value as a lua / midnight literal.
- **`tmpl()` takes any values** (numbers, lists, objects: `{{.page.title}}`),
  not just strings, and `{{lua .x}}` writes a lua literal.
- **`b64::enc` / `b64::dec`.**

### CLI blocks

- **`usage = "..."`** on the `cli` block: printed by `-h`/`--help` (above the
  flags) and by `fail.usage()`, and available as `cli.usage`.
- **`fail(msg [, code])`** in `fn` stops it with a clean error (no line of code)
  and exits with `code` (default 1). **`fail.usage([msg])`** prints the message,
  then the usage, and exits 2.

### Server

- **Dev mode (`--dev`):**
  - The page reloads (morphed in, keeping scroll, focus and input) when rest
    restarts, and swaps a stylesheet when its `.css` changes.
  - Script errors show in the browser.
  - Handler caches are off.
  - Works with `run -w` without a restart per change.
- **Precompressed files:** `app.js.br` / `app.js.gz` next to `app.js` in
  `directory` are sent in its place when the client accepts them. A stale one
  (older than the original) is ignored.
- **`dynamic` blocks** for `handler` and `middleware` (HCL's dynblock, like
  Terraform's), ex. a handler per page from a list in `locals`.
- **`browser_cache`** on handlers sets the `Cache-Control` max-age separately
  from `cache` (`"0s"` sends no-cache).
- **`name`** on the `server` block: the title of `-e openapi`, the install
  comment of `-e systemd`, and a prefix on the server's log lines.
- **`-f` can be a folder:** `rest -s -f /var/www/site.com` serves the `.rest`
  file directly in it that has a `server` block.
- **`rest -e systemd`** writes a `rest@.service` template unit, one process per
  site, run from `/var/www/<site>`.

### Fixes

- Errors that start or end with `[` / `]` print intact (`taybart/log` v1.6.9).
- Page morphing in dev mode.
- Nix modules and dependency hashes.

## [v0.12.0](https://github.com/taybart/rest/releases/tag/v0.12.0) - 2026-11-13

### Features

 - **Pages**: you can now render pages (#321492c).
   - Pages moved into their own `rest/pages` package so APIs can use it, with `embed.FS`
 support, `pages.LuaFuncs` and docs in `doc/PAGES.md` (#561bdb9).
   - New `pages.JSON` helper for passing Go data to page scripts (#ec9cef5).
   - Pages respect `omitempty`/`omitzero`, so Lua defaults fill in empty fields (#a1753d7).
   - Added a client-side example (#8312f33).
 - **Config**: new `config.default_language` (`"lua"` | `"midnight"`) sets the default parser
 (#9d0a95d).
 - **Midnight**: renamed the templating engine to midnight, moved it from `/x/` to main, and
 updated to the new syntax with `define:vars` support (#3728bcf).

### Performance

 - Pages render faster (#786d182).
 - Pages are now gzipped, using `gzip.BestSpeed` (#e67418e, #dba56b3).
 - `json.encode` key ordering and an `os.Stat` cache (#dba56b3).

### Fixes

 - Fixed a lock copy and the submit event in pages (inside the pages squash, #561bdb9).

### Dependencies

 - Bumped `github.com/taybart/midnight` to `v0.0.0-20261109172334-f697c48f2746` (#53f4705,
#bc88495, #5e75ab8, #b4f0f5b, #fd82dbb).

## [v0.11.0](https://github.com/taybart/rest/releases/tag/v0.11.0) - 2026-11-05

### Breaking changes

  - The multi-request "client" templates for go and js are removed. Exports now produce one snippet per request, and the built-in templates are curl, go and js.
  - Defining the same local twice in one file is now an error.
  - Default User-Agent is now rest-client/1.0 -> rest-client/2.0.

### Features

  - OpenAPI import and export (#13):
    - rest -i spec.json scaffolds a .rest file from an OpenAPI 3.x spec. --side client|server|both picks what it generates (default both). Input must be JSON.
    - The OpenAPI export turns server handlers into an OpenAPI 3.1 spec. expect blocks become parameters and request bodies, and named schemas become components.schemas.
  - `schemas` block: define a request or response shape once and use it as schemas.<name> in expect blocks. Postman and OpenAPI exports keep the names.
  - Handlers can validate requests: an expect block on a handler checks the incoming request's path, query, headers and body, and rejects mismatches with a 400.
  - `proxy` blocks:
    - proxy = "host" (or a proxy { target, strip, headers, insecure } block) on a handler, or on the server as a fallback for unmatched routes.
    - Streams SSE and chunked responses, forwards websockets, and sets X-Forwarded-* headers.
  - Erde scripting: any script can be written in erde with an <<ERDE heredoc. The experimental match statement is enabled.
  - WASM playground: a first version of a browser playground for rest.
  - Custom export templates:
    - Pass your own foo.<lang>.tmpl file.
    - Templates get the request split into parts (BaseURL, Query, RequestHeaders, Auth, UserAgent, …) alongside combined .URL() and .Headers() methods.
    - lit writes a correctly escaped literal for the template's language (sh, go, js, lua), and ident makes a valid identifier.
  - env("KEY", "default"): env takes an optional default value.
  - New lua helpers: html.escape/html.unescape and url.encode/url.decode.
  - Postman export runs expect checks as tests: status, header and JSON-schema body tests, with named schemas defined once at the collection level.

### Fixes

  - Locals are evaluated in dependency order, so references work in any order. Before, this failed intermittently.
  - Locals across imports: the importing file overrides its imports, later imports override earlier ones, and a library can still reference a local that only the importing file defines.
  - Namespaced imports no longer prefix request labels more than once (lib::lib::one).
  - Query parameters: a query string written inline in a request URL is no longer dropped when the request also has a query block. The block wins on conflicts.
  - Exports respect skip.
  - Postman export: URL path segments, query parameters, auth and JSON bodies are now exported correctly. Checked by running the collection through newman.

### Build

  - Nix builds use gomod2nix, so the vendor hash no longer needs manual updates (#29).
  - go-erde is pulled as a normal dependency instead of through a replace directive.

## [v0.10.2](https://github.com/taybart/rest/releases/tag/v0.10.2) - 2026-10-28

### Features

- **`--flags` CLI override** (`3e81b95`): Added `--flags` to force built-in `rest` CLI flags (such as `-l`, `-b`, and `-f`) and bypass `cli` block execution on files configured with `config { no_flags = true }` (e.g., for editor integrations like `rest.nvim`).
- **`lib.dump` & `tools.dump()`** (`dede613`): Renamed `lib.print_req_res` to `lib.dump` and added `tools.dump()` in Lua to print both the HTTP request and response dumps.

### Bug Fixes

- **Include request body in `rest.req.dump`** (`dede613`): Restore the consumed request body reader before dumping the HTTP request so `rest.req.dump` (and `lib.dump` / `lib.print_req`) includes the sent request body.

## [v0.10.1](https://github.com/taybart/rest/releases/tag/v0.10.1) - 2026-10-27

### Features

- **Default `Content-Type` header for JSON bodies** (`a7dc3aa`): Automatically adds `Content-Type: application/json` when a request has a valid JSON body and no `Content-Type` header is specified. Can be disabled per file via `config { default_content_type = false }`.
- **ULID & NanoID support** (`5165986`):
  - **Lua `ulid` module**: `ulid.new([ms])` / `ulid([ms])`, `ulid.is_ulid(str)`, and `ulid.timestamp(str)`.
  - **Lua `nanoid` module**: `nanoid.new([size [, alphabet]])` / `nanoid([size [, alphabet]])` and `nanoid.is_nanoid(str [, size])`.
  - **Lua `uuid` module**: Added `uuid.is_uuid(str)` alongside `uuid.newv4()` and `uuid.is_uuidv4(str)`.
  - **HCL & `expect`**: Added `ulid()` HCL function and `is.ulid` expectation matcher.

### Performance & Binary Size

- **Native Go Lua modules & dependency cleanup** (`9e7e995`, `61d6389`):
  - Replaced embedded Lua `json` and `uuid` implementations with native Go functions.
  - Replaced `golang.design/x/clipboard`, `gluamapper`/`mapstructure`, `golang.org/x/text/cases`, and `go/format` with lightweight stdlib implementations, reducing binary size by ~1.3 MB.

## [v0.10.0](https://github.com/taybart/rest/releases/tag/v0.10.0) - 2026-10-26

### New stuff

- `expect` body & header type matchers (`is.uuid`, `is.jwt`, `is.int`, `is.string`, `is("regex:...")`, etc.)
- Pre-canned `after` hooks (`lib.expected`, `lib.print_req_res`, `lib.inspect_res`, `lib.inspect_jwt`) and `lib::` helper functions (`lib::inspect_res`, `lib::export_res`, `lib::copy_res`, `lib::inspect_jwt`)
- `after = [...]` now accepts a list of hooks
- JWT signing, decoding, and verification in HCL (`jwt_sign`, `jwt_dec`) and Lua (`jwt.sign`, `jwt.decode`, `jwt.verify`, `jwt.is_valid`)
- Go-backed `base64` Lua module with URL-safe and unpadded options (`base64.encode(str, { url = true, raw = true })`)
- Server `middleware` blocks with shared `rest.ctx`
- Server `kv = { ... }` seeding, `setup` script, and concurrency-safe `kv` (`kv.del`, `kv.all`, nested tables)
- Cookie helpers (`rest.req:cookie`, `rest.res:cookie`, and structured `cookies` table in server responses)
- CLI `rest.loop()` support from `fn` with automatic `input` reading
- Bundled `rest` agent skill (`skills/rest/SKILL.md`)

**Full Changelog**: https://github.com/taybart/rest/compare/v0.9.3...v0.10.0

## [v0.9.3](https://github.com/taybart/rest/releases/tag/v0.9.3) - 2026-10-24

### Features

- Marshal body as form if header is present

**Full Changelog**: https://github.com/taybart/rest/compare/v0.9.2...v0.9.3

## [v0.9.2](https://github.com/taybart/rest/releases/tag/v0.9.2) - 2026-10-23

### Features

- add `rest.req:query("key")` and `rest.req:form("key")`

**Full Changelog**: https://github.com/taybart/rest/compare/v0.9.1...v0.9.2

## [v0.9.1](https://github.com/taybart/rest/releases/tag/v0.9.1) - 2026-10-21

### Features

- `cli.rest` for using the "rest" of the arguments

### Fixes

- Don't nuke exports table between request runs and cli

## [v0.9.0](https://github.com/taybart/rest/releases/tag/v0.9.0) - 2026-10-21

### New stuff

- server `--tailscale` flag, uses the tailscale api to add a tls cert to listen on you tailnet
- dynamic types in `try_exports`
- ability to use a heredoc style stdin with the rest cli (`rest <<EOF request "test" {...EOF`)
- use `github.com/taybart/args` for cli block flag parsing, this adds default values and short versions of the flag name
- `config { no_flags = true }` to turn off reserved flags for use in cli scripts

## [v0.8.4](https://github.com/taybart/rest/releases/tag/v0.8.4) - 2026-09-22

Fix large file downloads in rest server

## [v0.8.3](https://github.com/taybart/rest/releases/tag/v0.8.3) - 2026-09-09

Add `raw("connect")` for marking socket messages that are raw

## [v0.8.2](https://github.com/taybart/rest/releases/tag/v0.8.2) - 2026-09-09

Update deps

## [v0.8.1](https://github.com/taybart/rest/releases/tag/v0.8.1) - 2026-05-07

fix exports table sync between requests and in cli overwriting values

## [v0.8.0](https://github.com/taybart/rest/releases/tag/v0.8.0) - 2026-05-07

feat: cli blocks [docs](https://github.com/taybart/rest/blob/v0.8.0/doc/CLIENT.md#cli-block)

## [v0.7.3](https://github.com/taybart/rest/releases/tag/v0.7.3) - 2025-12-13

fix: nil checks
fix: respect server.Config.Quiet on "listening on.." message

## [v0.7.2](https://github.com/taybart/rest/releases/tag/v0.7.2) - 2025-12-11

Add `--list` flag
Add `--spa` and `spa = false` to set 404 behavior in servers

## [v0.7.1](https://github.com/taybart/rest/releases/tag/v0.7.1) - 2025-12-09

Fix issue where method in "from" block was not copied when receiving block did not have one defined

## [v0.7.0](https://github.com/taybart/rest/releases/tag/v0.7.0) - 2025-11-08

Rename post_hook -> after

## [v0.6.1](https://github.com/taybart/rest/releases/tag/v0.6.1) - 2025-10-31

Fixes to sockets

## [v0.6.0](https://github.com/taybart/rest/releases/tag/v0.6.0) - 2025-10-31

Working `exports`! fixes: #24

## [v0.5.2](https://github.com/taybart/rest/releases/tag/v0.5.2) - 2025-10-14

Update docs...

### Features

- `server.Serve`

## [v0.5.1](https://github.com/taybart/rest/releases/tag/v0.5.1) - 2025-10-14

### Bugfixes

- Decoding locals blocks now can use other locals blocks above them, note: cannot use locals in the same block as it leads to race conditions
- Allow leading `.` in basic template variables
- fixed how server cors works so that it allows all when turned on
- check all header values when expecting instead of first value in key

### Features

- Namespaced imports `filename::request_label`, can be turned off with `config { namespace_imports = false }`
- Ability to skip all imported blocks `config { skip_imported = true }`
- Add `expect` blocks for more complicated testing
- uuid/nanoid functions in templates and hcl
- Add `tools.lua` into lua runtime

updated server block changes are in `docs/SERVER.md` along with expect blocks in `docs/CLIENT.md`

## [v0.5.0](https://github.com/taybart/rest/releases/tag/v0.5.0) - 2025-10-03

Add server blocks and custom responses

```hcl
server {
  address = "localhost:18080"
  tls = "test/keys/example.com"
  quiet = true
  origins = ["*"]
  headers = {"x-custom-header": env("HEADER_VALUE")}
# serve a directory
  directory = "./test" # directory will override response
# not required, override the default response if needed
  response {
    status = 200
    body = {
      "custom": "response"
    }
  }
}
```

## [v0.4.2](https://github.com/taybart/rest/releases/tag/v0.4.2) - 2025-09-23

Add lua colors

## [v0.4.1](https://github.com/taybart/rest/releases/tag/v0.4.1) - 2025-07-20

feat: add labels and blocks for single request export

## [v0.4.0](https://github.com/taybart/rest/releases/tag/v0.4.0) - 2025-07-02

**Full Changelog**: https://github.com/taybart/rest/compare/v0.3.0...v0.4.0

### Added

- socket blocks
- socket repl
- templates and "basic" templates
- copy_from
- form function for url encoded bodies
- imports

## [v0.3.0](https://github.com/taybart/rest/releases/tag/v0.3.0) - 2025-06-17

### Client

Add lua interpreter for post processing, better body expression

### Server

__echo__ endpoint

## [v0.2.3](https://github.com/taybart/rest/releases/tag/v0.2.3) - 2025-04-10

Add server flags for setting allowed origins and tls key/cert

## [v0.2.2](https://github.com/taybart/rest/releases/tag/v0.2.2) - 2023-04-12

_No release notes._

## [v0.2.1-rc](https://github.com/taybart/rest/releases/tag/v0.2.1-rc) - 2022-09-06 (pre-release)

_No release notes._

## [v0.2.0-rc](https://github.com/taybart/rest/releases/tag/v0.2.0-rc) - 2022-09-05 (pre-release)

Move to hcl instead of bespoke language

## [v0.1.1](https://github.com/taybart/rest/releases/tag/v0.1.1) - 2020-12-08

Fix #15

## [v0.1.0](https://github.com/taybart/rest/releases/tag/v0.1.0) - 2020-11-02

Add support for runtime variables
```http
http://localhost:8080
POST /login
{
  "username": "test",
  "password": "password"
}

take auth_token as AUTH_TOKEN

---

http://localhost:8080
Authorization: Bearer ${AUTH_TOKEN}
GET /account
```

## [v0.0.1](https://github.com/taybart/rest/releases/tag/v0.0.1) - 2020-07-28

_No release notes._
