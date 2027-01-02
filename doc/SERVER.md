# Rest Server

## CLI

These flags are for a quick server without a file (`rest -s -d ./public`). With
`-f`, the file's `server` block has a setting for each (`address`, `directory`,
`cors`, ...), and passing one of these flags is an error.

```sh
    --addr, -a:
	Address to listen on
    --serve, -s:
	Run a server
    --dir, -d:
	Directory to serve
    --spa:
	Serve index.html in directory instead of 404
    --listing:
	List the files of folders without an index.html (never dotfiles)
    --file, -f:
	File to run
    --cors:
	Add cors headers
    --response, -r:
	Response to send, json file path or inline in the format {"status": 200, "body": {"hello": "world"}}
    --tls, -t:
	TLS path name to be used for tls key/cert (defaults to no TLS)
	ex: '-t ./keys/site.com' where the files ./keys/site.com.{key,crt} exist
    --tailscale:
	Serve https using this machine's tailscale cert (needs the tailscale cli and HTTPS enabled on the tailnet)
	listens on :8080 unless --addr is set so other tailnet devices can connect
    --quiet, -q:
	Don't log server requests
```

**response.json**

```json
{
  "status": 200,
  "headers": {
    "Content-Type": "application/json"
  },
  "body": {
    "custom": "response"
  }
}
```


### Routes

There are some built in routes to help with testing and development:

- `/__echo__` - returns the request headers (only ones that begin with `x-`) and body
- `/__ws__` - echo websocket messages back
- `POST /__quit__` - exit the server process

NOTE: these routes are only on a bare mock server (ex. `rest -s`). A server with
handlers, a `directory`, or a `proxy` doesn't have them, so nobody can stop your
site with `/__quit__`.


### Examples

```sh
# run server with default config (localhost:8080, 200 on any request, no cors)
rest -s

# serve a directory with cors and tls
rest -s -a 0.0.0.0:18080 -t ./tls/example.com -d ./dist --cors

# serve a directory over https to your tailnet at https://<machine>.<tailnet>.ts.net:8085
rest -s -a :8085 -d . --tailscale

# serve with a custom response
rest -s -r response.json
```


## Server rest file

```hcl
server {
    # the site's name (optional): the title of -e openapi, the install
    # comment of -e systemd, and a prefix on the server's log lines
    name    = "example.com"
    address = "localhost:18080"
    # TLS path name to be used for tls key/cert (defaults to no TLS)
    # ex: './keys/site.com' where the files ./keys/site.com.{key,crt} exist
    tls = "test/keys/example.com"
    # or serve https with this machine's tailscale cert instead (default false)
    # tailscale = true
    # don't dump requests (default false)
    quiet = true
    # what's in the request log (see Request log below)
    # log {
    #     headers = ["User-Agent", "Referer"]
    #     static  = true
    # }
    # add cors headers (default false)
    cors = true
    # serve a directory, this will override response if provided (except headers).
    # with handlers, it serves what they don't match (ex. css, images next to pages)
    # (files compressed ahead of time, ex. app.js.br, are sent in their place:
    # see Precompressed files below)
    directory = "./test"
    # should this be treated as a single page application (ie frontend routing) by returning index.html instead of 404 (default false)
    spa = true
    # list the files of folders without an index.html (default false, they're a 404)
    # listing = true
    # serve the corvid js library, for import ... from '@taybart/corvid' (default
    # false, see Corvid below)
    corvid = true
    # forward every request no handler matches to another server (see Proxying below)
    # proxy = "localhost:8081"
    # limits for stateful handlers and pages (see Stateful handlers below):
    # how many lua states are kept (default 1000), and for how long when unused (default 30m)
    max_states = 1000
    state_ttl  = "30m"
    # the biggest request body that's read, larger ones are a 413 (default "10MB",
    # "0" for no limit, see Limits below)
    max_body = "10MB"
    # how many requests can run lua at once (default 0, no limit, see Limits below)
    max_renders = 32
    # if you need a more complicated test server you can add specific handlers
    # handlers can share a path with different methods ("GET" "/path" and "POST" "/path"), "*" matches any method
    handler "GET" "/path" {
        # override responses and just serve a websocket echo path, or handle
        # connections with a script (see Websockets below)
        ws = true
        # either use lua to create a more complex response
        fn = "similar concept to the after hook in the client files (see hander fns below)"
        # keep the lua state between requests (see PAGES.md)
        # stateful = true
        # keep (GET) responses of fn / page for this long, by path, query, and
        # the vary headers (see PAGES.md)
        # cache = "1m"
        # vary = ["Accept-Language"]
        # the only query params it uses (default all, [] for none, see PAGES.md)
        # cache_query = ["page"]
        # how long browsers keep it (the Cache-Control max-age, default: cache),
        # "0s" makes them check every time (ex. a long cache, cleared on restart)
        # browser_cache = "0s"
        # for this long after cache, show the old page while a new one is made, which
        # then replaces its content (see PAGES.md)
        # stale = "24h"
        # or serve an interactive page, written with midnight markup (see PAGES.md)
        # page = <<-MIDNIGHT
        #   return <App/>
        # MIDNIGHT
        # or forward just this route to another server
        proxy = "localhost:8081"
        # or with options, use a block instead (see Proxying below)
        # proxy {
        #     target = "localhost:8081"
        #     strip  = "/api"
        # }
        # or use a response object to just have different responses per path
        response {
            status = 200
            headers = { "x-custom-header": "custom-header" }
            body = { "custom": "response" }
        }
    }
    # not required, override the default response if needed
    response {
        status = 200
        # add headers to response
        headers = {
            "x-custom-header": "custom-header",
            "x-env-header": env("HEADER_VALUE")
        }
        body = { "custom": "response" }
    }
    # run a script when the server starts, and then on an interval (see Jobs below)
    job "check api" {
        every = "1m"
        fn    = "assert(rest.request('health'))"
    }
}
```

### Request log (`log`)

Each request to a handler is logged with its status, client address, how long
it took, method, and path. A `log` block adds to that:

```hcl
server {
    log {
        # request headers to add to each line (default none)
        headers = ["User-Agent", "Referer"]
        # log every request for a file, not only the ones that fail (default false)
        static = true
    }
}
```

```
2026-12-24 23:22:19 [200] 1.2.3.4 451.958µs GET /markup ua="Mozilla/5.0 ..." ref="https://example.com/"
```

- `User-Agent` and `Referer` are `ua` and `ref`, other headers have their
  lowercase name. One the request doesn't have is `"-"`.
- Files are the ones from `directory`, and corvid's. Without `static`, only
  their errors are logged (ex. a 404 from something looking for `/.env`).
- Values are logged as they are, so leave out headers with secrets in them
  (`Cookie`, `Authorization`).
- Websocket connections are logged without the headers.
- `quiet = true` turns the request log off, `log` block or not.

### Corvid (`corvid = true`)

`corvid = true` serves [corvid](https://github.com/taybart/corvid), which is built
into rest, and lets pages import it by its package name:

```html
<script type="module">
  import { dom, network } from '@taybart/corvid'
  import { QR } from '@taybart/corvid/qr'
  import { onDarkMode } from '@taybart/corvid/style'
</script>
```

- Its modules are `dom`, `ls`, `network`, `qr`, `strings`, `style`, and `utils`. Only the
  ones a page uses are loaded, 13KB for all of them (gzipped).
- The names come from an import map, which is added to every html page a handler
  returns (ones with a `<head>`). If a page has its own, corvid is added to that,
  since some browsers only use the first one. One that already has
  `@taybart/corvid` is left alone.
- Files in `directory` are sent as they are, without an import map. Use the paths
  there: `/corvid.js` is `@taybart/corvid`, and `/corvid/qr.js` is
  `@taybart/corvid/qr`.
- A strict `Content-Security-Policy` blocks import maps, because they're inline. Use
  the paths there too.
- Its files come before ones with the same path in `directory`.
- The version is the one in the rest that's running, so it can change when rest is
  updated. A [packed server](#one-file--e-roost) keeps the one it was packed with.
- `-e static` writes its files too.

### Limits

- Request bodies are read into memory before a handler's script runs, so they can
  be at most `max_body` (default `"10MB"`, or ex. `"512KB"`, `"1GB"`, `"0"` for no
  limit). Larger ones get a `413`. A `proxy` without middleware or an `expect` body
  streams them, so it has no limit.
- When a visitor leaves before a `GET` is done, what its script is waiting for
  (`rest.request`, `sleep`, sqlite) is stopped, and logged as a `499`. With `cache`,
  it first gets 5 more seconds, since the next visitor could use the response. Other
  methods always finish, they can change things.

- `max_renders` is how many requests can run a script at once (middleware, `fn`, and
  `page`, and refreshes of `stale` pages). The rest wait up to 5 seconds for their turn, then get a
  `503` with `Retry-After`. Cached responses don't need a turn (without middleware),
  so they're still quick when a crawler asks for everything else. Websockets
  aren't counted. A script that sends requests to its own server needs a second turn
  for each, so leave room for those.

### Hidden files

A `directory` never serves dotfiles (`.env`, `.git/`, ...), except in
`/.well-known/`. A folder without an `index.html` is a `404` too, `listing = true`
(or `--listing`) lists its files instead, without the dotfiles.

### Browser caching of files

Files from `directory` are sent with `Cache-Control: no-cache`: browsers keep
them, but check for a newer one (a `304` if there isn't) before using them, so a
changed css / js file is never stale. To send something else, set `Cache-Control`
in the `headers` of the server's `response` block.

### Precompressed files

A `directory` can have files compressed ahead of time next to the originals:
`app.js.br` (brotli) or `app.js.gz` (gzip) next to `app.js`. A request for
`app.js` gets the compressed file instead, if the client accepts that encoding
(brotli first). Everything else is sent as is, and compressed as it's sent
when that's worth it (gzip, quickly).

Compressing ahead of time can go as far as you like, which is too slow to do
per request. For a big file the difference adds up, ex. a 6.4MB wasm file:

| | size |
|---|---|
| gzip, as it's sent (fastest level) | 2.05MB |
| `gzip -9`, ahead of time | 1.70MB |
| `brotli -q 11`, ahead of time | 1.25MB |

```sh
brotli -q 11 -k public/app.wasm   # app.wasm.br, keeping app.wasm
gzip -9 -k public/app.wasm        # app.wasm.gz, for clients without brotli
```

- The original has to be there too: it's what's sent to a client that accepts
  neither (and the compressed file is only ever an alternative to it).
- A compressed file older than its original (by more than a minute) is
  ignored, so if you forget to compress again after a change, the current file
  is sent instead of an old one.
- Browsers only ask for brotli over https (and localhost), so elsewhere on
  plain http they get the `.gz`.
- Range requests (ex. resuming a download) get the original.

### Handler functions

The handler function has access to the same lua tools as the client after hook.
The return must be a table (its the same type as the response block in HCL, plus an optional `cookies` table):
ex:
```lua
return {
    status = 200,
    headers = { ["X-Custom"] = "test" },
    cookies = {
        token = {
            value = "secret",
            path = "/",
            http_only = true,
            same_site = "strict", -- "lax", "strict", "none", "default"
            secure = true,
            max_age = 3600,
        },
        theme = "dark", -- shorthand for simple key=value cookies
    },
    body = json.encode({msg = "hello world"}),
}
```

Handler functions are passed a global `rest` table containing `rest.path`, `rest.ctx`, `rest.req`, and `rest.request` (see [Requests](#requests-restrequest)):

```lua
rest.req = {
    url = "http://localhost:18080/user/5",
    method = "GET",
    query = {},
    headers = {},
    cookies = {},
    body = "",
}
```

### Go functions (`restlua.LuaFuncs`)

A Go program can run a `.rest` file's server, and give its scripts Go functions, as a module:

```go
import (
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
	"github.com/taybart/rest"
	restlua "github.com/taybart/rest/lua"
)

func main() {
	restlua.LuaFuncs("app.db", map[string]lua.LGFunction{
		"find": func(l *lua.LState) int {
			user, err := db.Find(restlua.Context(l), l.CheckString(1))
			if err != nil {
				l.RaiseError("find: %s", err)
			}
			l.Push(luaconv.FromGo(l, map[string]any{"name": user.Name}))
			return 1
		},
	})
	r, err := rest.NewFile("server.rest")
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(r.RunServer())
}
```

```midnight
local db = require('app.db')
local user = db.find('alice')          -- Go errors are lua errors
local ok, err = pcall(db.find, 'nope')
```

- Every script can `require` it: handlers, pages, middleware, jobs, websockets, `setup`, `after` hooks, and `cli` blocks. A module file with the same name isn't used.
- Requests run at the same time, so the functions have to be safe to call concurrently.
- `restlua.Context(l)` is done when the script's request goes away (or a job times out).
- Add modules before running anything. They're for the whole process, and adding the same name twice panics.
- The `rest` binary doesn't have them, so scripts that use them only work in your program.

See [GROWING.md](GROWING.md) for when this is worth it, and an example that runs.

### Dynamic blocks

Block labels (ex. a handler's path) can't be expressions in HCL, so a
`dynamic` block (HCL's [dynblock](https://pkg.go.dev/github.com/hashicorp/hcl/v2/ext/dynblock)
extension, the same as Terraform's) makes blocks from a collection instead,
ex. a handler per page:

```hcl
locals {
  pages = [
    { path = "/", file = "index.md" },
    { path = "/docs", file = "docs.md" },
  ]
}

server {
  dynamic "handler" {
    for_each = locals.pages
    labels   = ["GET", handler.value.path == "/" ? "/{$}" : handler.value.path]
    content {
      page = tmpl(locals.page, { file = handler.value.file })
    }
  }
}
```

- `for_each` is a list, set, map, or object, one block per element.
  `handler.value` is the element and `handler.key` its index (or key), or
  name the variable w/ `iterator = page` (then `page.value`).
- `labels` are the block's labels, here the method and path, as expressions.
- `content` is the block's body. A script's language comes from its heredoc
  marker or `read()` extension like any handler's (else
  `config.default_language`).
- It works for `handler` and `middleware` blocks in a `server`. To skip some
  elements, filter the collection: `[for p in locals.pages : p if p.file != ""]`.

### Midnight scripts

Scripts (`fn`, `page`, `setup`, middleware) can be written in
[Midnight](https://github.com/taybart/midnight) instead of lua, with a `<<MN` or `<<MIDNIGHT` (or
`<<-MN` / `<<-MIDNIGHT`) heredoc, or by reading a `.mn` (or `.midnight`) file (`fn = read("./handler.mn")`).
Anything else is lua. midnight's `match` and markup work too.

Midnight modules can be `require`d too (`require('app')` finds `./app.mn`, `require('src/pages/home')` finds `./src/pages/home.mn`).
Scripts and modules are compiled once (a changed file is compiled again), so
they're cheap to use from every request.

### Pages, HTML, and stateful handlers

Handlers can return HTML (with midnight's markup), serve interactive `page`s, and
keep their lua state between requests (`stateful = true`): see
[PAGES.md](PAGES.md).

### Websockets (`ws`, `rest.ws.publish`)

`ws = true` echoes messages back. A script handles connections itself: it runs
before the connection is accepted (after the handler's `middleware` and
`expect`), and returns its callbacks, all optional:

```hcl
server {
  address = "localhost:8080"

  handler "GET" "/ws/{room}" {
    middleware = ["auth"]
    ws = <<-MN
      local room = "room:{rest.req:path_value('room')}"
      local count = 0 -- per connection
      return {
        open = ws -> { ws:subscribe(room) },
        message = (ws, msg) -> {
          count += 1
          rest.ws.publish(room, { text = msg.text, count = count })
        },
        close = (ws, code, reason) -> { print('closed', code, reason) },
      }
    MN
  }

  # anything the server runs can publish: handlers, page actions, middleware, ...
  handler "POST" "/deploy" {
    fn = <<-MN
      rest.ws.publish('room:status', <p>deployed {json.decode(rest.req.body).version}</p>)
      return { status = 204 }
    MN
  }
}
```

`rest.ws.publish(topic, message)` sends to every connection subscribed to the
topic, and returns how many that was. The callbacks' `ws` is their own connection:

- `ws:send(message)` - returns `false` if the connection is closed
- `ws:subscribe(topic)` / `ws:unsubscribe(topic)` - topics are any string, and
  closing unsubscribes from all of them
- `ws:close([code [, reason]])` - after what's already sent. The code is `1000`
  (the default), or `3000` to `4999`

**Messages**: strings are sent as is, tables as json, and markup elements as
html (escaped, like in pages). A received json object or array is a table,
anything else is a string (check `type(msg)`, clients can send whatever they like).

**Refusing connections**: return a response table instead of callbacks, ex.
`return { status = 403 }`, or do it in middleware.

**Reaching one user**: subscribe their connections to a topic of their own (each
tab is a connection). Take the user from something the server checked (ex. what
auth middleware put in `rest.ctx`), not from the path or query, or anyone can
subscribe to someone else's messages.

```midnight
local user = rest.ctx.user
return { open = ws -> { ws:subscribe("user:{user}") } }

-- elsewhere
if rest.ws.publish("user:{id}", 'your build finished') == 0 {
  -- they're not connected
}
```

**Updating a page**: browsers don't reconnect on their own, and what's published
while they're disconnected is lost (if that matters, keep the latest in `kv`,
and send it in `open`).

```html
<div id="status"></div>
<script>
  const connect = () => {
    const ws = new WebSocket('/ws/status')
    ws.onmessage = (e) => { document.getElementById('status').innerHTML = e.data }
    ws.onclose = () => setTimeout(connect, 1000)
  }
  connect()
</script>
```

On an interactive page, an action that changes the component around an element
also replaces what your js put in it, so keep the element outside of components
that change.

- Each connection has its own lua state (roughly 0.3-2MB), and its callbacks run
  one at a time. With only `open`, the state is closed after it runs, so
  connections that just listen are cheap. `max_states` doesn't limit connections.
- An error in a callback is logged, and closes the connection (`1011`).
- Clients can send messages up to 1MB. A client that's 256 messages behind is
  disconnected.
- Browsers can only connect from the server's own origin, unless `cors = true`.
- Topics are in memory: they're not shared between server processes.

See [examples/server/websocket.rest](./examples/server/websocket.rest).

### Requests (`rest.request`)

Scripts (handlers, pages, middleware, jobs, and `setup`) can run the file's `request`
blocks (including imported ones) with `rest.request(label [, ctx])` (or a
block index), see [CLIENT.md](CLIENT.md#running-requests-from-lua-restrequest).
`rest.ctx` is what request blocks see as `ctx`: each request has its own,
starting from what `setup` set in it. The server doesn't keep cookies from responses.

### Validating requests (`expect`)

A `handler` can declare what it accepts with an `expect` block, using the same `is` matchers as client `expect` blocks. Requests that don't match get a `400` with a JSON error naming the field, and the handler's `fn`, `proxy` or `response` never runs. Middleware runs first, so an unauthenticated request still gets your `401` rather than a `400`.

```hcl
handler "POST" "/login" {
    expect {
        headers = { "Content-Type" = is("regex:^application/json") }
        body = {
            username = is.not_empty
            password = is.string
            remember = is::optional(is.bool)
            scopes   = is::optional(is::array_of(is.string))
        }
    }
    fn = <<LUA
        local body = json.decode(rest.req.body) -- already known to be valid
        ...
    LUA
}

handler "GET" "/users/{id}" {
    middleware = ["auth"]
    expect {
        path  = { id = is.int }
        query = {
            fields = is::optional(is.string)
            tag    = is::optional(is::array_of(is("regex:^[a-z]+$"))) # ?tag=a&tag=b
        }
    }
    response { status = 200 }
}
```

```
POST /login {"username":"root"}  ->  400 {"error":"body.password: missing required field"}
GET /users/abc                   ->  400 {"error":"path.id: expected integer, got string (\"abc\")"}
```

- `headers`, `query` and `path` values are strings, but `is.int`, `is.number` and `is.bool` accept strings that parse as those types (`"4"`, `"1.5"`, `"true"`).
- Every key listed is required unless wrapped in `is::optional(...)`. Plain strings are compared exactly (`query = { format = "json" }`).
- Repeated query params and headers: scalar matchers check the first value (what `rest.req:query()` returns). `is::array_of(...)` checks every value.
- `body` is strict like client `expect` bodies: unexpected fields are rejected. Set `additional = true` in the `expect` block to allow unlisted fields at any depth (listed fields are still required and checked). A body that isn't JSON fails with `body: expected JSON`.
- `path` keys must match a `{wildcard}` in the handler path; a typo is a parse error.
- Shapes used by several handlers can be named in a `schemas` block and referenced as `schemas.<name>` (see [Schemas](CLIENT.md#schemas)).

### Exporting an OpenAPI spec

`rest -f api.rest -e openapi` writes the `server` block as an OpenAPI 3.1 spec (JSON), titled with the server's `name` (or the file name). Each `handler` becomes an operation:

- `expect.path`, `expect.query` and `expect.headers` become parameters, `expect.body` becomes the request body schema. Every path `{wildcard}` is declared, typed by `expect.path` when it's listed. `Content-Type`, `Accept` and `Authorization` aren't parameters in OpenAPI, an exact `Content-Type` in `expect.headers` picks the request body's media type instead.
- Matchers become JSON Schema: `is.int` -> `integer`, `is.uuid` -> `format: uuid`, `is("regex:...")` -> `pattern`, `is::array_of(x)` -> an array of `x`, `is::optional(x)` leaves the field out of `required`, literal values become `const`, and a literal list is an exact length tuple. Bodies get `additionalProperties: false` unless `additional = true`.
- Schemas used from a `schemas` block become `components.schemas` with the same name and are `$ref`'d, so importing the spec (into Postman, or anywhere else) keeps them as named schemas. A schema used both with and without `additional = true` gets a second definition (`pet_additional`), since that changes what it accepts.
- A `response` block becomes the documented response with its body as the example. Handlers with an `fn` or `proxy` get a `default` response, and handlers with an `expect` also document the `400` validation error.
- `handler "*"` is listed under get, post, put, patch and delete. `{rest...}` becomes `{rest}` (OpenAPI path parameters can't contain slashes), and websocket handlers are skipped.

`is.jwt` is approximated by a pattern since JSON Schema can't decode the token.

### Importing an OpenAPI spec

`rest -i spec.json` scaffolds a rest file from an OpenAPI 3.x spec and prints it, to edit from there. JSON only, convert YAML first (`yq -o json spec.yaml > spec.json`).

```sh
rest -i openai.json > api.rest                  # client requests and a test server
rest -i openai.json --side client > client.rest # just requests, pointed at the spec's server
rest -i openai.json --side server -a localhost:9000 > mock.rest
```

- The spec's `components.schemas` that are used become a `schemas` block, referenced as `schemas.<name>` instead of being repeated everywhere. A schema with `readOnly` fields also gets a `<name>_input` variant without them for request bodies. A schema that refers back to itself is cut with `is.any` where it recurses.
- `--side server` writes a `handler` per operation. Parameters and the JSON request body become an `expect` block (the reverse of the export mapping: `format: uuid` -> `is.uuid`, `pattern` -> `is("regex:...")`, string enums -> a regex, optional fields -> `is::optional`, `allOf` is merged). The first 2xx response's example becomes the `response`. When the spec has no example one is built from the schema, with the required fields plus optional ones the spec gives an example for.
- `--side client` writes a `request` per operation with example values for path params, required query params/headers and the body (built from the schema when the spec has no example, including strings that match a `pattern`). `expect` is the documented status and, when the response has a JSON schema, its body (so the same requests check the real API's responses against the spec). Bearer and header api key auth read `API_TOKEN` / `API_KEY` from the environment.
- With both (the default) the requests point at the generated server through `locals.base = env("BASE_URL", "http://localhost:8080")`, so `rest -s -f api.rest` in one terminal and `rest -f api.rest` in another exercises the whole API. Point `BASE_URL` at the real API to use the same requests against it.

Some things can't be expressed and are approximated or left out, with a comment where it matters:

- `oneOf`/`anyOf`, nullable fields and recursive schemas become `is.any`, matchers have no unions.
- Only JSON request bodies are validated/sent, other content types get a comment.
- Routes go's router can't hold (a parameter inside a segment like `/{id}.json`, or two patterns that overlap without either being more specific) are skipped in the server with the reason, and their requests say so.
- Path parameter names that aren't valid go identifiers are renamed (`{pet-id}` -> `{pet_id}`).

### Dev mode (`--dev`)

`rest -s -f site.rest --dev` is for working on a site:

- `__REST_DEV=1` is set before the file is parsed, so `env("__REST_DEV")` in
  the file (and `os.getenv` in pages) can tell
- `job` blocks don't run (every edit would run them all again)
- handler `cache` is off (no response cache or `Cache-Control`), `cache` on
  request blocks still works (so outside APIs aren't hit on every reload)
- html rest renders gets a small script (before `</body>`) that reloads the
  page when rest comes back after a restart (morphed in, like below)
- script errors show in the browser instead of an empty 500: over the last
  good page when a reload hits one, in an error page on a fresh load, and over
  an interactive page when an action fails. The page reloads once a change
  fixes it. While rest is down (ex. the rest file doesn't parse), a banner says
  so, and the page reloads when it's back. (Errors are also in rest's output.
  Without `--dev`, they're only there, since they can show script source.)

Under [run](https://github.com/taybart/run) with `-w`, rest handles file changes
itself instead of being restarted for every one:

```sh
run -w rest,mn,md,css rest -s -f . --dev
```

| change | what happens |
|---|---|
| the rest file, an import, or a file `read()` read | rest restarts (they're read when the file is parsed), then the page reloads like below |
| a `.css` file under `directory` | the page swaps that stylesheet, without reloading |
| anything else (pages and their modules, markdown, js, ...) | the page is re-rendered and morphed in (with idiomorph), so scroll, focus, and what's typed stay. Interactive pages (with actions) reload instead, their lua state is per page load |
| anything under the static export's output dir (`dist/`, see below) | nothing |

A batch of changes with a source in it anywhere restarts rest.

The page listens on `/_rest/dev` (server sent events) and loads idiomorph from
`/_rest/idiomorph.js` when it doesn't have it. Neither exists without `--dev`, and
without it no script is added.

### Static sites (`-e static`, `--new`)

A server block can be exported as a static site: develop it with `--dev`,
deploy the files.

```sh
rest --new my-site          # a new site: pages in midnight, make dev / make build
rest -f . -e static         # the server block's pages -> dist/
rest -f . -e static --out x # -> x/
```

The export requests each page through the server's own router (in-process, no
port), so middleware, `fn` / `page` / `response` / `proxy`, and patterns work
like when it's served, and writes each body to a file. The server's
`directory` is copied in first (except `.DS_Store` and `_*` files and dirs),
then the pages go over it. Every page is rendered before anything is
written, so a failing page leaves the last export as it was.

- **Which handlers:** every `GET` handler without path params. A handler
  with params lists its pages with `export`, and `export = false` leaves a
  handler out:

  ```hcl
  handler "GET" "/posts/{slug}" {
    export = ["/posts/hello", "/posts/again"]
    fn     = <<-MN
      return <Post slug={rest.req:path_value('slug')}/>
    MN
  }
  ```

  Handlers with params and no `export` are skipped (with a note).
- **Files:** `/`, `/x/` (and `/{$}`, `/x/{$}`) -> `index.html` in that dir,
  `/x.html` (any extension) -> that file, `/x` -> `x/index.html` (so `/x`
  works on any static host).
- **Status:** 2xx responses are written, and so are error responses for paths
  with an extension (ex. a `/404.html` handler that returns a 404, a static
  host's error page). A redirect, any other error (a 500, a 401 from
  middleware), or an interactive page / `stateful` handler (they keep a lua
  state, which a static file can't run) fails the export.
- **Requests:** a plain `GET`: no query, cookies, or `Accept-Encoding`, and never
  in dev mode (no dev script). `rest.req.url` is just the path, unless the
  server block has `export { base_url = "https://example.com" }`, which makes
  it the full url (ex. for canonical links).
- **Output dir:** `export { out = "..." }` or `--out` (default `dist`). It's
  cleaned first. It can't be the rest file's dir (or one above it), or
  overlap `directory`. A page that replaces a file from `directory` (ex. a
  stale `public/index.html` next to a `/{$}` handler) is noted. Dev mode
  ignores changes under it.

`rest --new <dir>` makes a site to start from (`dir` must not exist or be
empty): `server.rest` (`/` and `/404.html`), `src/layout.mn`,
`src/components/meta.mn` (title, description, canonical, og / twitter tags),
`src/pages/`, `public/` (css,
favicon), `dev.sh` (`run -w ... --dev`), a `Makefile` (`make dev`, `make build`,
`make clean`), and a `.gitignore` for `dist/`. Styles are a css file instead of
`css()`, so the site works with a strict `Content-Security-Policy`.

### One file (`-e roost`)

A server and the files it uses can be packed into one `.roost` file, which runs
anywhere rest is installed:

```sh
rest -f server.rest -e roost   # -> server.roost (--out x.roost for another name)
rest -s -f server.roost        # the same as rest -s -f server.rest
./server.roost                 # so is this
```

Nothing is unpacked, its files are used from memory. Run the export from the
folder the server is started in: `read()`, `directory`, `require` and `io.open` paths
are relative to that, and have the same path when packed.

**What's packed** is found from literal paths. The file isn't evaluated, so
packing doesn't need its env vars:

- the file, its `imports` (`lib:` and `../` ones too), and `read("...")` files
- modules scripts `require`, and the ones those require
- everything in `directory`, except `.DS_Store` and `.git`
- corvid, with [`corvid = true`](#corvid-corvid--true)

Every packed file is printed, with notes on what might be missing. Paths that are
computed, and files that scripts open with `io`, need `include` (paths, folders,
or globs, where `**` is any number of folders):

```hcl
server {
  pack {
    include = ["posts/**/*.md"]
  }
}
```

These aren't packed, and have to be where it runs: `tls` keys, absolute, `~/`
and `../` paths (except imports), and `.env` files (unless `include` names one).
It's a zip, so anyone who has it can read what's in it (`unzip -l
server.roost`).

`rest -f server.roost --list` (or `./server.roost --list`) prints what's in it,
without running it: its address and handlers, the env vars it reads (and if
they're set here, not their values), its files, and the notes from packing it.

**When it runs:**

- **Reads** look in the packed files, then on disk (relative to the working directory).
- **Writes** go to disk. `sqlite.open("site.db")` is `site.db` in the folder rest was
  started in, so data stays there when the file is replaced. Writing to a
  packed path is an error.
- `directory` is only served from the packed files. A folder with the same name where it's
  started isn't.
- `sqlite.open` and other programs (`io.popen`, `os.execute`) don't see packed files.
- Packed files stay in memory, so keep big ones (ex. video) out of it.
- `--dev` doesn't work with a packed server.

**Env vars** can be packed too, encrypted with [age](https://age-encryption.org), so
the machine it runs on only needs a key:

```hcl
server {
  pack {
    env        = ".env.prod"
    recipients = ["age1...", "age1..."]  # who can open it (public keys, fine to commit)
    password   = true                    # and / or a password, asked for when packing
    # (without either, packing makes a key and prints it)
  }
}
```

```sh
age-keygen -o key.txt                                      # prints the public key
REST_AGE_KEY="$(grep AGE-SECRET-KEY key.txt)" ./server.roost
./server.roost                                             # w/ password = true, asks for it
```

- They're only decrypted in memory, before the file is evaluated, and set as env
  vars: `env("X")` and `os.getenv` have them. Ones that are already set are kept.
- `REST_AGE_KEY` is used if it's set. Otherwise it asks for the password, if it has
  one and there's a terminal. Without a key that opens it, it doesn't start.
- With `password = true`, or without `recipients`, packing also makes a key that opens
  it, and prints it. It's a new one every time, so a service needs the new key with
  every deploy. With `recipients`, your own key keeps working.
- `rest -f server.roost -e key` (or `./server.roost -e key`) asks for the password and
  prints that key.
- With a password, anyone who gets the file can guess at it for as long as they like.
  Use a long one, or only `recipients`.
- Names aren't encrypted (`--list` shows them), and neither is anything else in
  the file.
- The env file is `NAME=value` lines, read like a shell would (`source .env`), but
  `$X` and commands are errors: put a value with a `$` in single quotes. The file
  itself is never packed.
- Running the unpacked `.rest` file doesn't use these settings.
- If a key leaks, change the secrets too: it still opens files packed before.

### Running as a service

`-f` can be a folder: `rest -s -f /var/www/site.com` serves the one `.rest` file directly in it that has a `server` block. Files in subfolders (ex. imports) don't count, and zero or several matches is an error. A folder without one can have a [`.roost`](#one-file--e-roost) instead, so a site can be deployed as one file.

`rest -e systemd` writes `rest@.service`, a systemd template unit that works for every site, so it doesn't need a file. With `-f site.com.rest` it also checks that the file has a `server` block and names the site in the install comment. It runs one process per site. `rest@<site>` runs `/usr/local/bin/rest -s -f .` from `/var/www/<site>`. Imports are relative to the rest file, but `read()`, `directory` and `require()` are relative to the working directory, so the whole site folder goes there, named after the site. The export never reads or copies anything else; the install comment uses the `server` block's `name`, or the folder's name. Edit the output if your paths differ.

```sh
# build for the server and install the binary there as /usr/local/bin/rest
make linux-amd64

# once: install the template unit
rest -e systemd > rest@.service
sudo cp rest@.service /etc/systemd/system/
sudo systemctl daemon-reload

# per site: copy the site folder to /var/www/site.com, then
sudo systemctl enable --now rest@site.com

journalctl -u rest@site.com -f # logs (each line has the site's name)
```

The unit runs as a `DynamicUser` with `ProtectHome=yes`, so the binary can't be in a home folder (ex. `/root/go/bin`) and files under `/var/www/site.com` need to be world readable. It restarts on failure. Deploying is copying the folder and running `systemctl restart rest@site.com`. Compressing `directory` files ahead of time (see [Precompressed files](#precompressed-files)) before copying means they aren't compressed per request.

For a packed server with encrypted env vars, give the unit its key with a file only
root can read:

```sh
sudo install -m 600 /dev/null /etc/rest-site.com.env   # then put REST_AGE_KEY=AGE-SECRET-KEY-... in it
sudo systemctl edit rest@site.com
# [Service]
# EnvironmentFile=/etc/rest-site.com.env
```

If you only have its password, get the key from the packed file on the server:

```sh
echo "REST_AGE_KEY=$(rest -f server.roost -e key)" | sudo tee /etc/rest-site.com.env >/dev/null
```

### Proxying

`proxy` forwards requests to another server and returns its response unchanged. The target can be `host:port` (assumed `http://`) or a full URL like `https://api.example.com`.

- On the `server` block, it's the fallback: requests that no `handler` matches (by path or method) are forwarded. Mock the routes you're working on and let everything else hit the real backend. `directory` takes priority if both are set.
- On a `handler`, it forwards only that route. The handler's middleware and `expect` validation run first, so you can put auth or request validation in front of a real backend.

Details:
- The request path is kept and appended to any path in the target, so `proxy = "localhost:8081/v2"` sends `/users` to `localhost:8081/v2/users`.
- The `Host` header is set to the target's host, so hosted APIs behind CDNs or virtual hosts work. The original host is sent as `X-Forwarded-Host`, along with `X-Forwarded-For` and `X-Forwarded-Proto`.
- Responses stream through as they arrive (SSE, chunked responses), websockets are forwarded, and the server's 15s timeouts don't apply to proxied requests.

#### Options

Like `expect`, `proxy` can be a value (`proxy = "localhost:8081"`) or a block with options (use one or the other, not both):

```hcl
handler "*" "/api/" {
    proxy {
        target = "https://staging.example.com"
        # remove a path prefix before forwarding: /api/users -> /users
        # (only at a segment boundary, so /apiary is left alone)
        strip = "/api"
        # set headers on the forwarded request, replacing what the client sent
        headers = {
            Authorization = "Bearer ${env("STAGING_TOKEN")}" # keep the token out of the frontend
            Cookie        = ""                               # empty removes the header
            # Host        = "api.internal"                   # overrides the Host rewrite
        }
        # skip TLS certificate verification for the target (e.g. a self-signed local backend)
        # insecure = true
    }
}
```

`strip` runs before the target's path is added, so `target = "localhost:8081/v2"` with `strip = "/api"` sends `/api/users` to `/v2/users`. Header values are evaluated once when the file loads (so `env()`, `locals` and `ctx` work), not per request.

`insecure` only applies to the proxy it's set on, and the server prints a warning at startup for each one. It's separate from `insecure_no_verify_tls` in the `config` block, which only affects client requests, so turning verification off for your local mock server doesn't also turn it off for a proxy to a real backend.

```hcl
server {
    address = "localhost:8080"
    proxy   = "https://api.example.com"

    # mock the new endpoint locally...
    handler "GET" "/users/{id}/settings" {
        response {
            status = 200
            body   = { theme = "dark" }
        }
    }

    # ...validate writes before they reach a local backend...
    handler "POST" "/users" {
        middleware = ["auth"] # see Middleware below
        expect {
            additional = true
            body       = { name = is.not_empty, email = is.email }
        }
        proxy = "localhost:8081"
    }

    # ...and everything else (including GET /users) goes to api.example.com
}
```

### Seeding State (`kv` and `setup`)

You can pre-populate the in-memory `kv` cache declaratively in HCL with `kv = { ... }`, or run one-time startup logic with `setup = <<LUA ... LUA` (or both—`kv` is loaded first, then `setup` runs):

```hcl
server {
    address = "localhost:18080"

    kv = {
        db = {
            users = {
                1 = { name = "Bryan Cranston", role = "dad" },
                4 = { name = "Frankie Muniz", role = "middle" },
            }
        }
    }

    setup = <<LUA
        kv.set("boot_token", uuid.newv4())
    LUA
}
```

`setup` can also use `rest.request`, and what it sets in `rest.ctx` is where every request's `ctx` starts:

```hcl
setup = <<LUA
    assert(rest.request("login")) -- its after hook sets rest.ctx.token
LUA
```

An error in `setup` (or a failed `assert`, or `fail()`) stops the server from starting, and rest exits with an error. A static export (`-e static`) fails too. With `--dev` it's only logged, so the server stays up while you fix the script.

For data that should outlive the server (or is too big for memory), use `sqlite` (see [SQLite](CLIENT.md#sqlite)). A database is opened once per path and shared by every request, so handlers can just open it:

```hcl
setup = <<MN
    sqlite.open("data/app.db"):exec("create table if not exists hits (path text, at integer)")
MN

handler "GET" "/{$}" {
    fn = <<MN
        local db = sqlite.open("data/app.db")
        db:exec("insert into hits values (?, ?)", rest.req.url, os.time())
        return { status = 200, body = json.encode(db:row("select count(*) as n from hits")) }
    MN
}
```

### Jobs (`job`)

A `job` block is a script the server runs on its own, when it starts and then on an interval:

```hcl
server {
    address = "localhost:18080"

    job "check api" {
        every   = "1m"
        timeout = "30s"
        fn = <<MN
            local res, err = rest.request("health")
            kv.set("api", { ok = res != nil, err = err })
        MN
    }
}
```

- The first run is right away, once `setup` is done and the server is listening. Every restart runs it again, so a job that shouldn't (ex. a daily email) has to keep when it last ran, in `sqlite` for example.
- `every` is the time between the starts of two runs, counted from when the server started (not aligned to the clock). Without it, the job runs once: for slow startup work that shouldn't hold up the server like `setup` does, or a worker that loops with `sleep`.
- A job never overlaps itself: if a run is still going when the next one should start, that one is skipped.
- `timeout` stops a run that takes longer, whatever it's waiting for (a request, `sleep`, sqlite, or a loop). The default is `every`, a job without either has no limit.
- An error (or `fail()`) is logged, and the job runs again at its next interval. `rest.request` returns its errors, use `assert(rest.request("health"))` to have them logged.
- Each run has a new lua state, with the same globals as `setup` (`kv`, `sqlite`, `rest.request`, `rest.ws.publish`, ...), and a `rest.ctx` starting from what `setup` set in it. There's no `rest.req`, and what the script returns is ignored.
- Jobs don't run in dev mode (`--dev`), which restarts for every edit, or for a static export.
- Stopping rest doesn't wait for a job that's running.

See [examples/server/jobs.rest](./examples/server/jobs.rest).

### Middleware

You can define reusable `middleware` blocks in `server` and reference them on any `handler` via `middleware = ["name"]` (including `fn`, `response`, and `proxy` handlers).

- If a middleware returns `nil` (or nothing), execution proceeds to the next middleware or handler.
- If a middleware returns a response table (e.g. `return { status = 401, body = ... }`), it short-circuits the request and sends that response immediately.
- Middleware and handler `fn` scripts share `rest.ctx` (a table) for passing values downstream within the same request. Request blocks run with `rest.request` can use them too, as `ctx.<key>`.
- `rest.ctx` is new for every request, also in `stateful` handlers and page actions (middleware runs again for those). For a websocket it lasts as long as the connection.
- An `after` hook's values are set in the same `rest.ctx`, so a hook that sets `rest.ctx.user` replaces the one your middleware set.

```hcl
server {
    address = "localhost:18080"

    middleware "auth" {
        fn = <<LUA
            local token = rest.req:cookie("token") or rest.req:bearer_token()
            if token ~= kv.get("last_token") then
                return {
                    status = 401,
                    body = json.encode({ error = "unauthorized" }),
                }
            end
            rest.ctx.token = token
        LUA
    }

    handler "GET" "/user/{id}" {
        middleware = ["auth"]
        fn = <<LUA
            return {
                status = 200,
                body = json.encode({
                    id = rest.req:path_value("id"),
                    token = rest.ctx.token,
                }),
            }
        LUA
    }
}
```

`rest.req` also provides helper methods (called with `:`):

- `rest.req:path_value(key)` - get a route path parameter (e.g. `{id}` from `/user/{id}`)
- `rest.req:query(key)` - get the first value of a query parameter (or `nil`)
- `rest.req:query_values(key)` - get all values of a query parameter as a table (or `nil`)
- `rest.req:header(key)` - case-insensitive lookup returning the first header value and matched key (or `nil`)
- `rest.req:header_values(key)` - case-insensitive lookup returning all values for the header as a table and matched key (or `nil`)
- `rest.req:cookie(name)` - get the value of a request cookie by name (or `nil`)
- `rest.req:bearer_token()` - extract the token from the `Authorization: Bearer <token>` header (or `nil`)

**Modules**

There are some global modules available in the lua runtime.

- `json` - encode and decode json (`json.encode(tbl)`, `json.decode(str)`)
- `jwt` - sign, decode, and verify JWTs (`jwt.sign(claims, secret [, opts])`, `jwt.decode(token)`, `jwt.verify(token, secret [, opts])`, `jwt.is_valid(token [, secret, opts])`). To verify with a public key, set the algorithm you expect too (`jwt.verify(token, key, 'RS256')`): `HS*` tokens are only accepted with a PEM key if you ask for them
- `form` - encode and decode url-encoded form/query strings (`form.encode(tbl)`, `form.decode(str)`)
- `colors` - adds terminal color escape codes and formatting functions for extra points
- `inspect` - used to inspect lua values
- `base64` - encode and decode base64 (`base64.encode(str [, { url = true, raw = true }])`, `base64.decode(str)`)
- `url` - escape and unescape url components (`url.escape(str)` / `url.unescape(str)` for query values, space is `+`; `url.path_escape(str)` / `url.path_unescape(str)` for path segments, space is `%20`)
- `html` - escape and unescape html entities (`html.escape(str)`, `html.unescape(str)`)
- `uuid` - generate and validate UUIDs (`uuid.newv4()`, `uuid.is_uuid(str)`, `uuid.is_uuidv4(str)`)
- `ulid` - generate and validate ULIDs (`ulid.new([ms])` or `ulid([ms])`, `ulid.is_ulid(str)`, `ulid.timestamp(str)`)
- `nanoid` - generate and validate NanoIDs (`nanoid.new([size [, alphabet]])` or `nanoid([size [, alphabet]])`, `nanoid.is_nanoid(str [, size])`)
- `tools` - various helper functions, check out the [tools](https://github.com/taybart/rest/blob/main/lua/modules/tools.lua) module for commented functions
- `kv` - in-memory key/value store that persists between requests (concurrency-safe)
    - `kv.get(key)` - get value from kv cache, returns nil if key doesn't exist
    - `kv.set(key, value)` - set a key's value, can be any Lua value or nested table (passing `nil` deletes the key). Tables are copied, and one that contains itself is an error
    - `kv.del(key)` - delete a key from the kv cache
    - `kv.all()` - return a table of all key/value pairs in the kv cache

See [examples/server](./examples/server) for a more detailed examples
