---
name: rest
description: Write, run, test, debug, and export `.rest` files using the `rest` HCL-based HTTP/WebSocket client, mock server, and interactive CLI builder. Use this skill whenever the user mentions `.rest` files, asks to make or run a `rest` file/script/server/client, uses `rest` HCL blocks (`request`, `server`, `socket`, `cli`, `config`, `locals`, `expect`, `handler`, `middleware`), or wants to quickly mock an HTTP/WebSocket server or test HTTP endpoints using `rest`.
---

# `rest` (`.rest` HCL Files)

`rest` is an HCL-based HTTP/WebSocket client, mock/dev server, and interactive CLI builder with an embedded Lua runtime.

For full reference documentation and working examples, read:
- `references/CLIENT.md` — Detailed client config, functions, Lua `after` hooks, `expect` matchers, WebSockets, `ctx`, and `cli` blocks.
- `references/SERVER.md` — Detailed server config, routes, `handler` functions, `middleware`, scheduled `job`s, `kv` store, and `setup` hooks.
- `references/PAGES.md` — HTML apps on the server: returning midnight markup, interactive `page` handlers, fetching data with `rest.request`, and stateful handlers.
- `references/GROWING.md` — When a project outgrows a `.rest` file: what to try first, and running it from a Go program that gives its scripts Go functions (`restlua.LuaFuncs`).
- `references/examples/` — Complete client (`references/examples/client/`) and server (`references/examples/server/`) `.rest` files.

---

## Running `rest` from the CLI

### Client & CLI Tools
```sh
# Run all non-skipped requests in a file in order
rest -f api.rest

# Run a single request by label or 0-based index
# (use --flags to override config.no_flags = true on CLI scripts)
rest -f api.rest -l "login"
rest --flags -f script.rest -l "specific_label"
rest -f api.rest -b 0

# List request labels in a file
rest -f api.rest --list

# Run from stdin / heredoc without creating a file
rest <<'EOF'
request "check" {
  url   = "https://httpbin.org/get"
  after = lib.inspect_res
}
EOF

# Ignore failures and run all blocks
rest -f api.rest --ignore-fail

# Run test blocks: every test in file order, or one by name
rest -f api.rest -T
rest -f api.rest -T checkout

# Run WebSocket block: interactive REPL, full playbook order, or a single entry
rest -f api.rest -S
rest -f api.rest -S run
rest -f api.rest -S ping

# Export requests to another format (curl, go, js, postman; use `ls` to list)
rest -f api.rest -e curl
rest -f api.rest -l "login" -e curl

# systemd template unit rest@.service: rest@<site> runs `rest -s -f .` in /var/www/<site>
# (see references/SERVER.md#running-as-a-service)
rest -e systemd  # -f site.rest also checks the file has a server block

# static sites: scaffold one, then export the server block's GET pages + directory to dist/
# (handlers w/ path params need export = ["/posts/a", ...]; see references/SERVER.md#static-sites--e-static---new)
rest --new my-site
rest -f . -e static [--out dir]

# pack a server and the files it uses into one file, which runs from memory (writes go to the cwd)
# (computed paths need pack { include = ["posts/**"] } in the server block; see references/SERVER.md#one-file--e-roost)
rest -f server.rest -e roost [--out x.roost]
rest -s -f server.roost   # or ./server.roost
# encrypted env vars: pack { env = ".env.prod", recipients = ["age1..."], password = true } (either or both)
REST_AGE_KEY=AGE-SECRET-KEY-... ./server.roost  # w/o the key it asks for the password, or doesn't start
rest -f server.roost -e key   # print its key, w/ the password (packing prints it too, a new one each time)
rest -f server.roost --list  # what's in it: handlers, env vars, files, packing notes
```

### Server
```sh
# Run the `server {}` block in a .rest file
rest -s -f server.rest
# dev mode: __REST_DEV=1, no handler cache, pages reload/morph on file changes under `run -w`
# (see references/SERVER.md#dev-mode---dev)
run -w rest,mn,md,css rest -s -f . --dev

# Quick ad-hoc server without a .rest file (default localhost:8080)
rest -s -a localhost:18080 -d ./dist --spa --cors
rest -s -r '{"status": 200, "body": {"ok": true}}'
rest -s -d . --tailscale
```

---

## Core File Structure & Client Syntax

A `.rest` file can contain `imports`, `config`, `locals`, `request`, `socket`, `cli`, and `server` blocks. You can even put `server {}` and test `request` blocks in the same `.rest` file (`rest -s -f file.rest` runs the server; `rest -f file.rest` runs the client requests against it).

### `config`, `locals`, and `imports`
```hcl
imports = [
  "./base.rest",                # requests are base::label
  "lib:work/auth",              # from the global lib: $REST_LIB dirs, then ~/.config/rest/lib (.rest optional)
  { pauth = "lib:personal/auth" }, # alias -> pauth::label; one key per object
]
locals {
  # an import's own locals, by namespace: the value it defines, not overridable.
  # set a shared base request's locals.url from a constant the lib exports
  url = imports.base.prod_url
}

config {
  no_cookies             = false
  no_follow_redirect     = false
  user_agent             = "rest-client/2.0"
  insecure_no_verify_tls = false
  namespace_imports      = true  # prefixes imported request labels with `filename::label`; two imports with the same file name error, alias one
  skip_imported          = false # set true when importing a shared library of base requests
  no_flags               = false # set true in executable `cli` scripts so custom flags can use any name
  default_content_type   = true  # automatically adds Content-Type = "application/json" for JSON bodies when no Content-Type header is set
  resolve                = { "api.example.com:443" = "127.0.0.1:8443" } # like curl --resolve/--connect-to: dial elsewhere, keep Host/SNI. ports are optional
}

# Note: locals are preprocessed across the file; the last value assigned to a key wins globally.
locals {
  base_url = env("API_URL", "http://localhost:18080") # default when unset or empty
}
```

### `request` Blocks, `expect`, and `after` Hooks
```hcl
request "login" {
  url    = "${locals.base_url}/login"
  method = "POST"
  # Map/object bodies are JSON-encoded and set `Content-Type: application/json` automatically
  body   = { username = "root", password = "secret" }

  expect {
    status  = 200
    headers = { "content-type" = "application/json" }
    # Note: every key returned in a JSON object must be matched in `expect.body`
    # (use `is.any`, `is.object`, etc. for fields you don't care about), or it fails with `unexpected field`.
    # Or set `additional = true` to allow unlisted fields at any depth.
    body    = {
      token = is.uuidv4
      id    = is.int
      code  = is("regex:^[A-Z]{3}-[0-9]+$")
    }
  }

  # `after` accepts a pre-canned `lib.*` hook, helper call, `<<LUA ... LUA` string, or a list of hooks
  after = [
    lib.expected,
    lib::inspect_res("id", "token"),
    lib::export_res({ auth_token = "token" }),
  ]
}

request "get profile" {
  url          = "${locals.base_url}/me"
  bearer_token = ctx.auth_token # required, so no ctx::try: it should fail if "login" didn't set it
  query        = { expand = "roles" }
  expect       = 200
  after        = [lib.expected, lib.inspect_res]
}
```

- **Template requests (`skip = true` & `copy_from`):** A request with `skip = true` won't run during `rest -f` and can be inherited via `copy_from = "label"` (or `"imported_file::label"` when `namespace_imports = true`). Only create a base request when sharing multiple fields (such as auth, headers, method, and `after` hooks) across several requests or importing a request library — for a shared URL prefix or reusable payload map, use `locals` instead.

### Built-in HCL Functions & Matchers
- **Environment & Files:** `env("VAR")`, `env("VAR", "default")` (falls back when unset or empty; the default is only evaluated then). Conditionals only evaluate the branch they pick, so `env("PASSWORD", locals.prod ? op::read("op://...") : "admin")` only calls `op` for prod with `PASSWORD` unset, `read("./path/to/file")`, `op::read("op://vault/item/field" [, account])` (1Password secret via the `op` CLI, cached per run; `env("PASSWORD", op::read(...))` lets an env var override it without calling `op`; prefer it over pasting secrets into the file)
- **IDs:** `uuid()`, `ulid()`, `nanoid([size [, alphabet]])`
- **Encoding & Templates:** `json::enc(map)`, `json::dec(str)`, `b64::enc(str)`, `b64::dec(str)`, `jwt::sign(claims, secret [, opts])`, `jwt::dec(token)`, `form(map)`, `btmpl(str, map_or_list)`, `tmpl(str, map)` (go template; map values can be lists / objects, `{{lua .x}}` writes a lua literal), `lua::enc(value)` (an HCL value as a lua / midnight literal) (`json_enc`, `json_dec`, `b64_enc`, `b64_dec`, `jwt_sign`, `jwt_enc`, `jwt_dec` are the deprecated names, they warn)
- **`ctx`:** values shared between requests, for the whole run (or one request on a server). Scripts set them with `rest.ctx.<key> = ...` (or `lib::export_res`), requests read them with `ctx.<key>`.
  - **Use `ctx.<key>` directly for anything that has to exist** (auth tokens, ids from an earlier response, anything a previous request sets). It's supposed to fail when the value isn't there: the error names the missing key and line, before anything is sent. Don't guard against it.
  - **`ctx::try("key", default)` is only for optional values**, where the request is still correct with the default, ex. `ctx::try("page", 1)`, or `ctx::try("id", 8863)` so a block also runs on its own. If the only default you can think of is `""`, `"none"`, or a placeholder, the value is required: use `ctx.<key>`.

    ```hcl
    bearer_token = ctx.auth_token                # right: fails if login didn't run
    bearer_token = ctx::try("auth_token", "")    # wrong: sends an unauthenticated request, and the real problem shows up as a confusing 401
    ```
  - In scripts a missing `rest.ctx.<key>` is `nil`, not an error: use `assert(rest.ctx.<key>, 'run login first')` if it's required.
  - `exports.<key>`, `rest.exports`, `exports::try`, and `try_exports` are the old names. Don't write them in new files, and the same rule applies when updating old ones: an `exports::try` on a required value becomes `ctx.<key>`, not `ctx::try`.
- **Pre-canned `after` hooks (`lib`):**
  - `lib.expected` — checks the `expect` status/block and fails the run on mismatch (always include in `after` when both `expect` and `after` are set, as custom `after` hooks override automatic `expect` checking unless `lib.expected` or `tools.expected()` is called)
  - `lib.inspect_res`, `lib.inspect_req`, `lib.inspect_jwt` — decode and pretty-print response/request body or JWT
  - `lib.dump`, `lib.print_req`, `lib.print_res`, `lib.print_body`, `lib.print_label`
- **Hook helper functions (usable directly in `after = [...]`):**
  - `lib::inspect_res("id", "nested.field")` or `lib::inspect_res({ alias = "nested.field" })`
  - `lib::inspect_req("field")`
  - `lib::inspect_jwt()` or `lib::inspect_jwt("auth.token", "sub", "role")`
  - `lib::export_res("id", "token")` or `lib::export_res({ auth_token = "auth.token" })`
  - `lib::copy_res("token")` (copies field or whole body to clipboard)
- **`expect` matchers (`is`):**
  - `is.uuid`, `is.uuidv4`, `is.ulid`, `is.nanoid`, `is.jwt`, `is.email`, `is.url`
  - `is.string`, `is.number`, `is.int`, `is.bool`, `is.array`, `is.object`, `is.null`, `is.any`, `is.not_empty`
  - `is("regex:<pattern>")` or `is("regex", "<pattern>")`
  - `is::optional(<matcher>)` (may be absent; `null` is not absent), `is::array_of(<matcher>)` (every element matches); they nest
  - the same matchers work in a server `handler`'s `expect { headers, query, path, body }` block (see the server section)

---

## Custom Lua in `after` Hooks

When writing `after = <<LUA ... LUA`:
- **Which language:** match whatever the file or project already uses (`<<LUA` vs `<<MN`, `.lua` vs `.mn`). If there's nothing to match, default to Lua.
- **Midnight:** use `<<MN ... MN` or `<<MIDNIGHT ... MIDNIGHT` (or `<<-MN` / `<<-MIDNIGHT`) to write any script (`after`, `cli` `fn`/`loop`, `server` `setup`/`fn`/`page`) in [Midnight](https://github.com/taybart/midnight) instead, or `read("./x.mn")` (the `.mn` or `.midnight` extension makes it midnight). A script referencing a local (`after = [lib.expected, imports.base.hook]`) takes the local's marker; mixing lua and midnight parts in one script is an error. Any other heredoc marker or plain string is lua. `require('name')` also finds `./name.mn`. Same globals. In midnight, `"{x}"` interpolates; use `'...'` for literal braces. midnight has `match`: `match x { 1 | 2 => { ... } _ if cond => { ... } _ => { ... } }` (patterns compare w/ `==`, no fallthrough, `break`/`continue` apply to the enclosing loop).
- **Globals:** `json` (`encode`/`decode`), `jwt` (`sign`/`encode`, `decode`, `verify`, `is_valid`), `form` (`encode`/`decode`), `inspect` (`inspect(v)`, `inspect.print(v)`), `colors`, `base64` (`encode(str [, opts])`, `decode(str)`), `url` (`escape`/`unescape` for query values, `path_escape`/`path_unescape` for path segments), `html` (`escape`/`unescape` entities), `uuid` (`newv4`, `is_uuid`, `is_uuidv4`), `ulid` (`new([ms])` / `ulid([ms])`, `is_ulid`, `timestamp`), `nanoid` (`new([size [, alphabet]])` / `nanoid(...)`, `is_nanoid(str [, size])`), `sqlite` (`sqlite.open(path)` → `db:exec(sql, ...)` (`{ changes, last_id }`), `db:query(sql, ...)` (list of rows), `db:row(sql, ...)` (first row or nil), `db:tx(fn)`; `?` args / one list, or `:name` with one table; opened once per path and shared across server requests, WAL; see `references/CLIENT.md#sqlite`), `tools` (`tools.expected()`), `copy(val)`, `fail(msg [, code])`.
- **`fail(msg [, code])` vs `error(msg)`:** `fail` stops the script (after hook, `cli` `fn`, server script) with a clean error, no line of code / traceback; prefer it for expected failures. `code` is the exit code when it ends a `cli` (default 1). In a `cli` with `usage = "..."`, `fail.usage([msg])` prints `msg` then the usage and exits 2, and `cli.usage` is the string; `-h`/`--help` print the usage and flags without running `fn`.
- **Request & Response (`rest.req`, `rest.res`):**
  - Fields: `rest.req.body`, `rest.req.headers`, `rest.req.cookies`, `rest.req.method`, `rest.req.query`, `rest.req.url`, `rest.req.dump`
  - Fields: `rest.res.body`, `rest.res.headers`, `rest.res.cookies`, `rest.res.status`, `rest.res.dump`
  - Methods (use `:`): `rest.req:header("name")`, `rest.req:query("key")`, `rest.req:cookie("name")`, `rest.req:bearer_token()`, `rest.res:header("name")`, `rest.res:cookie("name")`
- **Sharing state to subsequent requests:** `rest.ctx.my_key = "value"`
- **Running request blocks from lua:** `local res, err = rest.request("label" or index, { id = 1 })` (in `cli` fns and server handlers/pages/middleware/`setup`). The table is set in `rest.ctx` first (read it in the block with `ctx.id` / `ctx::try("id", default)`); runs `expect` + `after` like `-l` (what the hook sets in `rest.ctx` is set in the caller's); returns a `rest.res`-like table with `:json()` — or, if the after hook `return`s values, those instead (copied as data), so post-process in the block's hook — or `nil, err`. A block with an after hook only checks `expect` if the hook includes `lib.expected`. Works on `skip = true` / skipped imported blocks. `timeout = "10s"` on a block (or in `config`, no limit by default) makes a slow response a `nil, err`. In a server, each request has its own `ctx` (seeded from `setup`'s; also new for each page action and `stateful` request, so keep values in locals and pass them, or set them in middleware), and no cookie jar. Make outbound requests this way, as request blocks, not ad hoc. Add `cache = "5m"` to a block to keep its 2xx responses (keyed by everything sent; shared across server requests; `expect`/`after` still run; only applies to `rest.request`, not `rest -f`; a cached response's `:json()` is decoded once and shared read-only, so writing to it errors — copy first).

---

## Building Executable CLI Tools (`cli` Block)

Add `#!/usr/bin/env rest` and `config { no_flags = true }` to create standalone CLI scripts (`chmod +x tool.rest && ./tool.rest`):

```hcl
#!/usr/bin/env rest

config { no_flags = true }

cli {
  # printed by -h/--help (with the flags, fn doesn't run) and fail.usage(); also cli.usage
  usage = "usage: tool.rest [--loud] <user>"
  flags = {
    loud = {
      desc  = "Verbose output"
      short = "l"
      bool  = true
    }
  }

  fn = <<MIDNIGHT
    -- Flags are on `cli.<name>` (or `cli["flag-name"]`); positional args on `cli.rest` (`cli.rest:string()`)
    local user = cli.rest[1]
    if !user { fail.usage('no user given') }       -- msg, then the usage, exit 2
    local res, err = rest.request('fetch user', { user = user })
    if err { fail("couldn't get {user}: {err}") }  -- exit 1 (or fail(msg, code))
    if cli.loud { print(res.body) }
    -- Optional: call `rest.loop()` to enter the interactive `loop` block if defined
  MIDNIGHT
}

request "fetch user" {
  url   = "https://api.example.com/users/${ctx.user}"
  after = lib::export_res({ result = "name" })
}
```
For interactive REPL loops (`loop = <<LUA ... LUA`, `PROMPT`, `input`, `goto continue`), consult `references/CLIENT.md`.

---

## Tests (`test` Block)

A `test` runs request labels in order, sharing `ctx` and cookies between its steps. Each test starts fresh, so list the login step in every test that needs it. Run with `-T` / `-T NAME`. A plain `rest -f` ignores tests.

```hcl
test "checkout" {
  ctx     = { sku = "abc-1" }                         # optional, seeds ctx before the first step
  order   = ["lib::login", "create cart", "add item"] # skipped and imported requests are allowed
  cleanup = ["delete cart"]                           # runs even when a step fails
}
```

A test stops at the first failing step (request error, `expect` mismatch, or `fail()` in `after`). In tests, `expect` is checked even when an `after` hook doesn't call `lib.expected`. Exits non-zero if any test failed. Labels are checked only when the test runs. See `references/CLIENT.md#tests`.

---

## WebSockets (`socket` Block)

```hcl
socket {
  url = "ws://localhost:8080/ws"
  run = {
    delay = "100ms"
    order = ["connect", "sub", "noop"] # "noop" waits one delay interval for server messages
  }
  playbook = {
    connect = raw("CONNECT ${env("TOKEN")}")       # sends raw text frame without JSON quotes
    sub     = { msg = "subscribe", chan = "news" } # JSON-encoded automatically
  }
}
```

`headers = ["Name: value"]` (strings, not a map). In a `cli`, `local ws, err = rest.socket()` connects to the socket block (read when called, so `${ctx.token}` from a login works), `rest.socket("ws://...")` to a url, or `rest.socket({ url, origin, headers = { Name = "v" }, print = true })` (`print` prints messages as they arrive instead of keeping them for `recv`). Then `ws:send(string | table)` (tables as json), `ws:run("entry")` / `ws:run()` (playbook entry / run order), `ws:recv([seconds])` (next message as a string; `nil, "timeout"` or `nil, "closed: <code> <reason>"`), `ws:close()`. `send`/`run` return `true` or `nil, err`. See "Sockets in a cli" in `references/CLIENT.md`.

---

## Mock & Dev Server (`server` Block)

Run with `rest -s -f server.rest`. Built-in debug routes (unless overridden): `/__echo__`, `/__ws__`, `/__quit__`.

```hcl
server {
  address   = "localhost:18080"
  cors      = true
  quiet     = false
  # log { headers = ["User-Agent", "Referer"] } # add to the request log (one attribute per line; static = true logs files too)
  # directory = "./public"  # with handlers: serves whatever no handler matches
  # spa       = true
  # corvid    = true  # built in corvid js library, w/ an import map: import { dom } from '@taybart/corvid', '@taybart/corvid/qr', ... (static files: '/corvid.js', '/corvid/qr.js')
  # tls       = "./keys/site.com" # expects .key and .crt
  # tailscale = true

  # Seed in-memory concurrency-safe `kv` store
  kv = {
    users = {
      "1" = { name = "Alice" }
    }
  }

  # Optional one-time startup Lua hook (an error stops the server from starting, except w/ --dev)
  setup = <<LUA
    kv.set("boot_token", uuid.newv4())
  LUA

  middleware "auth" {
    fn = <<LUA
      local token = rest.req:cookie("token") or rest.req:bearer_token()
      if token ~= kv.get("boot_token") then
        return { status = 401, body = json.encode({ error = "unauthorized" }) }
      end
      rest.ctx.token = token -- pass data to downstream handlers via `rest.ctx`
    LUA
  }

  handler "GET" "/health" {
    response {
      status = 200
      body   = { ok = true }
    }
  }

  handler "GET" "/users/{id}" {
    middleware = ["auth"]
    fn = <<LUA
      local id = rest.req:path_value("id")
      local users = kv.get("users")
      local user = users and users[id]
      if not user then
        return { status = 404, body = json.encode({ error = "not found" }) }
      end
      return {
        status  = 200,
        headers = { ["X-Req-Token"] = rest.ctx.token },
        body    = json.encode(user),
      }
    LUA
  }
}
```
Run a script on a schedule with a `job` block in `server`: `job "name" { every = "1m"; timeout = "30s"; fn = <<-MN ... MN }` (one attribute per line). It runs at startup, then every interval (once without `every`), never overlaps itself, and is stopped after `timeout` (default: `every`; no limit without either). Same globals as `setup` (no `rest.req`); errors are logged, so `assert(rest.request('health'))` to see failures. Doesn't run with `--dev`.

Handlers can share a path with different methods (`handler "GET" "/x"` + `handler "POST" "/x"`; `"*"` = any method). Labels can't be expressions, so to make handlers (or middleware) from a collection use a `dynamic "handler" { for_each = locals.pages; labels = ["GET", handler.value.path]; content { ... } }` block (HCL's dynblock, like Terraform's; `handler.value` / `handler.key`). Forward to another server with `proxy = "localhost:8081"` on the `server` block (fallback for anything no handler matches, so you can mock some routes and proxy the rest) or on a `handler` (one route, after its middleware and `expect`). For options use a block instead: `proxy { target = "...", strip = "/api", headers = { Authorization = "Bearer ${env("TOKEN")}", Cookie = "" } }` (one attribute per line; `strip` removes a path prefix; empty header value removes it; `insecure = true` skips TLS verification for that proxy only, independent of `config { insecure_no_verify_tls }`). For cookie options in server responses, WebSocket handlers (`ws = true` echoes; `ws = <<-MN ... MN` returns `{ open = ws -> {}, message = (ws, msg) -> {}, close = (ws, code, reason) -> {} }` with `ws:send`/`subscribe(topic)`/`unsubscribe`/`close`, or a response table to refuse; any server script can `rest.ws.publish(topic, string | table | markup)`), proxy details, and full `kv` methods (`kv.get`, `kv.set`, `kv.del`, `kv.all`), consult `references/SERVER.md`.

**HTML & interactive pages (midnight markup):** midnight scripts have midnight's `markup` on, so a handler can `return <html>...</html>` (rendered as `text/html`; or `{ status = 404, body = <p>...</p> }`). A `page` handler (instead of `fn`) serves an interactive page: functions in `on*` attributes (`onclick={() -> { ... }}`, `onsubmit={e -> { ... e.form.field }}`) run on the server and only changed components are sent back. Actions are POSTs to the page's own path (so no other `POST` handler there), and the page's middleware runs for them.

```hcl
handler "GET" "/{$}" {
  page = <<-MIDNIGHT
    local App = require('app')   -- ./app.mn
    return <App name={rest.req:query('name')}/>
  MIDNIGHT
}
```
```midnight
-- app.mn
local { state, css } = require('midnight.markup')
local s = css({ btn = { font_weight = 'bold', ['&:hover'] = { color = 'gold' } } }) -- scoped, s.btn is the class
local Counter = () -> {
  local st = state({ count = 0 })        -- per component instance
  return <button class={s.btn} onclick={() -> { st.count += 1 }}>{st.count}</button>
}
return (props) -> <html><body><h1>hi {props.name || 'you'}</h1><Counter/></body></html>
```
Each page load gets its own lua state (module-level variables are per page). `stateful = true` does the same for an `fn` handler (`rest.state` is the id, sent back in the `X-Rest-State` header). Limits: `server { max_states = 1000, state_ttl = "30m", max_renders = 32, max_body = "10MB" }` (`max_renders`: requests running lua at once, default no limit, others wait 5s then get a 503); a closed state gets a 410 (pages reload). In markup: `{expr}` children / attributes, `class="a {b}"` interpolates, `{...props}` spreads, `<style>`/`<script>` content is raw css/js, `{--[[ comment ]]}`. Use `&&` / `||` / `!=` (midnight, not lua's `and`/`or`/`~=`). `cache = "1m"` on a GET `fn`/`page` handler serves its 200 responses from memory, keyed by path + query (+ `vary = ["Header"]`; `cache_query = ["page"]` limits it to the query params the handler uses, `[]` for none, others are removed from the request): only for output that's the same for every visitor; interactive pages and cookie-setting responses are never cached; middleware still runs. See `references/PAGES.md` (HTML, pages, fetching data w/ `rest.request`, caching, stateful handlers).
