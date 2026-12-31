# Rest Client

Rest uses HCL to define requests and run them.
It also has a lua interpreter to post-process responses.

1. [Cli](#client-cli)
1. [Config/Locals](#configlocals)
1. [Request Blocks](#request-blocks)
1. [Functions](#functions)
1. [After Hooks](#after-hooks)
1. [Export](#export-to-a-different-language)
1. [Sockets](#sockets)
1. [CLI Block](#cli-block)

## Client cli

```sh
# run file
rest -f FILE_NAME
# run block 0-based
rest -f FILE_NAME -b BLOCK_NUMBER
# run by label (request "LABEL_NAME" {)
rest -f FILE_NAME -l LABLE_NAME
# run test blocks, all or one (test "TEST_NAME" {)
rest -f FILE_NAME -T
rest -f FILE_NAME -T TEST_NAME
# run from stdin / heredoc
rest <<'EOF'
request "test" {
  url = "https://httpbin.org/get"
}
EOF
```

You can also turn a rest file into an executable script by adding a shebang at the top (see below):

```hcl
#!/usr/bin/env rest

cli {
  ...
}
```

Then make it executable and run it directly:

```sh
chmod +x mytool.rest
./mytool.rest --name Alice
```

When invoked via shebang, rest will automatically use the script file as `-f`, so you don't need to pass it explicitly.


## Config/Locals

The config block is used to set global options for the client, there can only be one config block

```hcl
# defaults
config {
  # when true, all cookies are ignored
  no_cookies = false
  # when true, all redirects are ignored
  no_follow_redirect = false
  # override default user agent
  user_agent = "rest-client/1.0"
  # don't verify tls certs
  insecure_no_verify_tls = false
  # add filename prefix to imported requests label -> filename::label
  namespace_imports = true
  # don't execute requests that were imported (library creation)
  skip_imported = false
  # disable built-in rest CLI flags so the cli {} block owns all flags
  no_flags = false
  # automatically set Content-Type = "application/json" when body is JSON and no Content-Type header is specified
  default_content_type = true
  # override default parser lua|midnight
  default_language = "lua"
  # how long a response can take, for requests that don't set their own timeout (default no limit)
  timeout = "30s"
  # connect somewhere else for a host, like curl's --resolve/--connect-to (default none)
  resolve = {
    "api.example.com"     = "10.0.0.5"       # any port, connects to the same one
    "api.example.com:443" = "127.0.0.1:8443" # only this port, wins over the one above
  }
}
```

`resolve` only changes the address that's connected to. The url, `Host` header, cookies, and TLS (SNI and verifying the cert) still use the host's name, so it's for trying a server before its DNS changes, going around a CDN, or picking one server behind a load balancer. It's for every request and socket in the file, including redirects, and those hosts skip `HTTP_PROXY`/`HTTPS_PROXY`. IPv6 addresses need brackets when they have a port (`"[::1]:8443"`). It isn't used from imported files, and doesn't affect a server's `proxy`.

Locals just set variables that can be referenced in request blocks, there can be many locals blocks.

- A local can reference any other local, in any `locals` block and in any order, they're evaluated dependencies first. Locals that depend on each other in a loop are an error.
- Each local can only be defined once per file.
- A file's locals override the same names in the files it imports, and a later import overrides an earlier one. That makes locals in an imported file defaults: the library sets them, the file importing it can replace them.
- An imported file can also use a local it never defines and leave it to the file importing it.

```hcl
# lib.rest
locals {
  user = "guest" # a default
}
request "profile" {
  url = "${locals.url}/users/${locals.user}" # url comes from whoever imports this
}

# main.rest
imports = ["./lib.rest"]
locals {
  url  = "https://api.example.com"
  user = "taylor" # overrides lib's default
}
```

An import's own locals are also `imports.<namespace>.<name>` (the same namespace as its requests, `lib::label`, or its alias). That's the value the import defines, what the importing file sets in `locals` doesn't change it, so a library can hold constants next to the requests that use them:

```hcl
# base.rest
config { skip_imported = true }
locals {
  prod_url    = "https://api.example.com"
  staging_url = "https://staging.example.com"
}
request "health" {
  url = "${locals.url}/health"
}

# main.rest
imports = ["./base.rest"]
locals {
  url = imports.base.staging_url # base::health uses it
}
```

Import paths are relative to the importing file. Absolute paths and `~/` (your home directory) also work. `read()` expands `~/` the same way.

#### Global library

Paths starting with `lib:` are looked up in your library instead, so templates and base requests you use everywhere can live in one place:

```hcl
imports = [
  "lib:work/auth",                 # ~/.config/rest/lib/work/auth.rest, requests are auth::label
  { pauth = "lib:personal/auth" }, # an alias, requests are pauth::label
  "./helpers.rest",
]
```

- The library is `$XDG_CONFIG_HOME/rest/lib`, `~/.config/rest/lib` by default (macOS too).
- `REST_LIB` adds dirs searched first, separated by `:` like `PATH`, e.g. `REST_LIB=~/work/rest-lib`. The first match wins.
- `.rest` is added when the name has no extension.

#### Namespaces

With `namespace_imports` (the default), an import's requests are labeled `<file name>::<label>`, the file name without its directory or extension. Two imports with the same name are an error, give one an alias with `{ alias = "path" }`. An alias is always used, even with `namespace_imports = false`. Each alias object takes one key, so the imports keep their order.

### Schemas

`schemas` blocks name matchers so `expect` blocks (client or server) can share them. They work like locals (any order, once per file, importers override) and can reference each other and locals.

```hcl
schemas {
  category = { id = is.int, name = is.string }
  pet = {
    id       = is.int
    name     = is.not_empty
    category = is::optional(schemas.category)
  }
}

request "list pets" {
  url = "http://localhost:8080/pets"
  expect {
    status = 200
    body   = is::array_of(schemas.pet)
  }
}
```

A schema is a value, so it can't contain itself (`pet = { parent = schemas.pet }` is a cycle), use `is.any` or `is.object` at the point it would recurse.

A schema keeps its name, so exports can too: the OpenAPI export writes it as `components.schemas.pet` and the Postman export as `schemas.pet` in its test scripts. That also means a schema is one opaque matcher, `schemas.pet.id` doesn't work, put shared parts in their own schema instead.

## Request Blocks

Requests are defined in the `request` block (duh), they require some kind of label.

```hcl
request "my request" {
  # skip request, this is useful when creating a base request
  # skip is not copied over and not used when comparing requests
  skip = false

  # when run from lua (rest.request), keep successful responses for this long
  # (see "Running requests from lua")
  # cache = "5m"

  # fail if the whole response (with its body) takes longer than this. Default:
  # the config block's timeout, or no limit ("0s" is no limit too)
  timeout = "10s"

  # url must include protocol (http(s) for now)
  url = "http://localhost:8080/"

  # if not specified, defaults to GET
  method = "GET"

  # there are convenience keys to set auth headers
  # basic auth can be set
  basic_auth = "username:password"
  # or a bearer token can be used
  bearer_token = "token"

  # map of headers, Host replaces the one from the url (but not tls's sni, for
  # that keep the name in the url and use config's resolve)
  headers = { "X-Test" = "test" }

  # only single level query params are allowed so maps must be explicitly defined
  query = {
    b = "2"
    "config[key]" = "value"
  }

  # body can look like a json object or a regular hcl map or a string
  # maps/objects are marshalled to JSON by default (and Content-Type = "application/json"
  # is added automatically unless another Content-Type header is set or default_content_type = false),
  # or url-encoded automatically if headers includes Content-Type = "application/x-www-form-urlencoded"
  body = { test: "body" } # or body = { test = "body" }

  # cookies can be set for a single request
  cookies = { a = "1" }

  # if you only want to check the status code
  expect = 200
  # otherwise, use the expect block, this will take priority over the expect status above
  # if a hook is not defined response code will be checked agains this value and fail if it
  # doesn't match (ie return 1), fields are optional (you can just check one or more of them)
  expect {
    status = 200 # response must have status code
    headers = { # response must contain these headers (only checks provided headers)
      "x-custom-header" = "custom-header"
      "x-request-id"    = is.uuid
    }
    body = { # response must match this JSON shape and values
      "test": "response",
      "token": is.uuidv4,
      "count": is.int,
      "code": is("regex:^[A-Z]{3}-[0-9]+$")
    }
    # optional: set exact = true to require raw byte-for-byte body string equality
    # exact = true
    # optional: by default every field in the response must be listed in body (else `unexpected field`),
    # set additional = true to allow unlisted fields at any depth (listed fields are still required)
    # additional = true
  }

  # is a string (or list of strings), heredoc (<<IDENT ... IDENT) is a good way to set it
  # using LUA as the ident can make some editors highlight the code better
  after = "see after hooks below"
}
```

## Functions

There are a few functions that can be used in a rest file:

- `env("VALUE")` - grab an environment variable
- `env("VALUE", "default")` - grab an environment variable, falling back to `"default"` if it is unset or empty. The default is only evaluated when it is needed, so `env("PASSWORD", op::read("op://..."))` doesn't call `op` when `PASSWORD` is set. Conditionals (`cond ? a : b`) also only evaluate the branch they pick
- `op::read("op://vault/item/field")` / `op::read("op://vault/item/field", "my.1password.com")` - read a secret from 1Password with the `op` CLI (`op read`). The optional second argument is the account (sign-in address, account ID or email, like `op --account`), without it `op` uses `OP_ACCOUNT` or its default. Each reference is read once per run and cached in memory (never on disk)
- `read("./filepath")` - read a file into the rest file, this will just be read into a string so it can be used anywhere (ex. request body,
- `json::enc({key = "value"})` - turn an HCL table into a string value, useful for templates
- `json::dec("{\"string\": \"json\"}")` - turn an string into a table value
- `b64::enc("text")` / `b64::dec("dGV4dA==")` - base64 encode / decode a string
- `jwt::sign({sub = "123", role = "admin"}, "secret", {alg = "HS256", expires_in = 3600})` - sign a JWT token (supports `HS256`/`384`/`512`, `RS256`/`384`/`512`, `ES256`/`384`/`512`, `EdDSA`)
- `jwt::dec(token)` - decode a JWT's claims into an HCL object without verifying the signature
- `form({key = "value"}")` - turn map value into a url-encoded form string
- `btmpl("{\"string\": \"{{named}}\"}", {named = "world"})` - execute a basic template replacing named or indexed values if second argument is an array
- `tmpl("{{{if .named}}\"string\": \"{{.named}}\"{{end}}}", {named = "world"})` - execute a go template with a map. Values can be anything (strings, numbers, lists, objects: `{{.page.title}}`), and `{{lua .page}}` writes a value as a lua (and midnight) literal, like `lua::enc`
- `lua::enc({title = "x", tags = ["a", "b"]})` - turn an HCL value into a lua (and midnight) literal, `{ tags = { 'a', 'b' }, title = 'x' }`: single quoted strings, sorted keys, `nil` for null
- `ctx::try("key", "default")` - a value from [`ctx`](#ctx), or `"default"` if it isn't set (`ctx.key` is an error then). `exports::try` and `try_exports` are old (deprecated) names
- `raw("CONNECT token")` - mark a [socket](#sockets) playbook entry to be sent as a raw text frame instead of being JSON encoded
- `is.<type>` / `is("...")` - expectation matchers for `expect { body = ... }` and `expect { headers = ... }`:
  - `is.uuid`, `is.uuidv4`, `is.ulid`, `is.nanoid`, `is.jwt`, `is.email`, `is.url`
  - `is.string`, `is.number`, `is.int`, `is.bool`, `is.array`, `is.object`, `is.null`, `is.any`, `is.not_empty`
  - `is("regex:<pattern>")` or `is("regex", "<pattern>")` - match a string against a regular expression
  - `is::optional(<matcher>)` - the field (or header) may be absent; if present it must match. `null` does not count as absent
  - `is::array_of(<matcher>)` - every element must match, e.g. `is::array_of(is.string)` or `is::array_of({ id = is.int })`
  - these compose: `is::optional(is::array_of({ id = is.int, note = is::optional(is.string) }))`

For example (more examples in [examples/client](examples/client)):

```hcl
locals {
    # contents of body.json: { "hello": "from a file" }
    partial_body = read("./body.json")
}

request "my request" {
  url = "http://localhost:8080/"
  headers = {
    "Authorization" = "Bearer ${env("token")}"
  }
  # will be {"test": {"hello": "from a file"}}
  body = {
    test: json::dec("${locals.partial_body}")
  }
  # or just used directly
  body = json::dec(locals.partial_body)
  # or url encoded form string
  body = form({ hello = "world" })
}
```

## After Hooks

Hooks are defined in the `after` field. They are lua functions that are executed after the response is received. They can be used to do fancy lua stuff.

Scripts (`after`, `cli` `fn`/`loop`, `server` `setup`/`fn`/`page`) can also be written in [Midnight](https://github.com/taybart/midnight) by using a `<<MN` or `<<MIDNIGHT` heredoc (or `<<-MN` / `<<-MIDNIGHT`), or by reading a `.mn` (or `.midnight`) file (`read("./hook.mn")`). A script that's a local, like `after = [lib.expected, imports.base.grab]`, gets its language from the local's definition, so a library can hold hooks in either language. A list's parts are joined into one script, so they can't mix languages (that's an error). Any other script is lua (or `config { default_language }`). Both run in the same runtime, so the globals below are the same. midnight's `match` statement (and markup, see [PAGES.md](PAGES.md)) work too:

```midnight
match rest.res.status {
  200 | 201 => { print("ok") }
  _ if rest.res.status >= 500 => { fail("server error") }
  _ => { print("unexpected {rest.res.status}") }
}
```

```hcl
request "user" {
  url   = "http://localhost:8080/user"
  after = <<MIDNIGHT
    local { name } = json.decode(rest.res.body)
    print("hello {name}")
  MIDNIGHT
}
```

### Pre-canned Hooks (`lib`) and Hook Functions

For common tasks, you don't need to write a `<<LUA` block. You can use the built-in `lib` table, hook functions, or pass a list of hooks to run in sequence:

- `lib.dump` - print the full HTTP dump of both request and response
- `lib.print_req` - print the HTTP request dump
- `lib.print_res` - print the HTTP response dump
- `lib.print_body` - print the raw response body
- `lib.inspect_res` - JSON-decode and `inspect.print` the response body
- `lib.inspect_req` - JSON-decode and `inspect.print` the request body
- `lib.inspect_jwt` - decode and `inspect.print` the JWT header and claims from the response or request bearer token
- `lib.expected` - run `tools.expected()` to validate the `expect` block/status
- `lib::inspect_res("id", "name")` / `lib::inspect_res(["id", "name"])` / `lib::inspect_res({ user_id = "user.id" })` - after hook helper that decodes the JSON response body and prints selected fields (supports dot-paths)
- `lib::inspect_req("id", "name")` - after hook helper that decodes the JSON request body and prints selected fields
- `lib::inspect_jwt()` / `lib::inspect_jwt("auth.token", "sub", "role")` - after hook helper that decodes and pretty-prints a JWT from the response or request bearer token
- `lib::export_res("id", "name")` / `lib::export_res({ token = "auth.token" })` - after hook helper that sets fields from the JSON response body in `rest.ctx`
- `lib::copy_res("token")` - after hook helper that copies a field from the JSON response body (or the whole body if no key is passed) to the clipboard

```hcl
request "login" {
  url    = "http://localhost:8080/login"
  method = "POST"
  expect = 200
  after  = [
    lib.expected,
    lib::inspect_res("id", "name"),
    lib::export_res({ token = "auth.token" }),
  ]
}

request "debug" {
  url   = "http://localhost:8080/debug"
  after = lib.dump
}
```

### Lua Runtime

There are a couple of global libraries available to you:

*encoders/decoders*
- `json` - encode and decode json (`json.encode(tbl)`, `json.decode(str)`)
- `jwt` - sign, decode, and verify JWTs (`jwt.sign(claims, secret [, opts])`, `jwt.decode(token)`, `jwt.verify(token, secret [, opts])`, `jwt.is_valid(token [, secret, opts])`). To verify with a public key, set the algorithm you expect too (`jwt.verify(token, key, 'RS256')`): `HS*` tokens are only accepted with a PEM key if you ask for them
- `form` - encode and decode url-encoded form/query strings (`form.encode(tbl)`, `form.decode(str)`)
- `base64` - encode and decode base64 (`base64.encode(str [, { url = true, raw = true }])`, `base64.decode(str)`)
- `url` - escape and unescape url components (`url.escape(str)` / `url.unescape(str)` for query values, space is `+`; `url.path_escape(str)` / `url.path_unescape(str)` for path segments, space is `%20`)
- `html` - escape and unescape html entities (`html.escape(str)`, `html.unescape(str)`)

*ids*
- `uuid` - generate and validate UUIDs (`uuid.newv4()`, `uuid.is_uuid(str)`, `uuid.is_uuidv4(str)`)
- `ulid` - generate and validate ULIDs (`ulid.new([ms])` or `ulid([ms])`, `ulid.is_ulid(str)`, `ulid.timestamp(str)`)
- `nanoid` - generate and validate NanoIDs (`nanoid.new([size [, alphabet]])` or `nanoid([size [, alphabet]])`, `nanoid.is_nanoid(str [, size])`)

*storage*
- `sqlite` - sqlite databases, see [SQLite](#sqlite) below (`sqlite.open(path)`, `db:exec(sql, ...)`, `db:query(sql, ...)`, `db:row(sql, ...)`, `db:tx(fn)`)

*utils*
- `colors` - adds terminal color escape codes and formatting functions for extra points
- `inspect` - used to inspect lua values
- `tools` - various helper functions (such as `tools.expected()`), check out the [tools](https://github.com/taybart/rest/blob/main/lua/modules/tools.lua) module for commented functions

Additionally there are a few global functions available to you:
- `copy("value")` - copy a value to the clipboard, if the value is a table it will be marshalled to json
- `sleep(seconds)` - wait, `seconds` can be a fraction (`sleep(0.5)`) or a duration
                    (`sleep("500ms")`). (A server drops a response that takes
                    longer than 15s, so keep it short in handlers.)
- `fail("message" [, code])` - stop the hook (or `cli` `fn`, or server script) with a clean
                    error, no line of code or traceback like `error("message")` adds.
                    It stops right there, so nothing after it runs. `code` is the
                    exit code when it ends a `cli` (`1` by default). It's a lua
                    error, so `pcall` / `catch` can catch it.

Hooks are also passed a `rest` table that contains the following:

`rest.label` - the label of the request block

`rest.req` - the request object

```lua
{
  body = "" -- string representation of the request body (can be parsed with json.decode())
  headers = {}, -- headers table of the request
  cookies = {}, -- cookies table that was sent during the request
  method = "GET", -- method used for the request
  query = {}, -- query table of the request
  url = "https://httpbin.org/get" -- url used for the request
  dump = "" -- formatted full request in http format
}
```

*methods*:
- `rest.req:query(key)` - get the first value of a query parameter (or `nil`)
- `rest.req:query_values(key)` - get a table of values for a query parameter (or `nil`)
- `rest.req:header(key)` - case-insensitive lookup returning the first header value and matched key (or `nil`)
- `rest.req:header_values(key)` - case-insensitive lookup returning a table of values and matched key (or `nil`)
- `rest.req:cookie(name)` - get the value of a request cookie by name (or `nil`)
- `rest.req:bearer_token()` - extract the token from the `Authorization: Bearer <token>` header (or `nil`)

`rest.res` - the response object

```lua
{
  body = "" -- string representation of the response body (can be parsed into a lua table with json.decode())
  cookies = {}, -- cookies that were set during the request
  headers = {}, -- headers table returned by the server
  status = 200 -- status code returned by the server
  dump = "" -- formatted full response in http format
}
```

*methods*:
- `rest.res:header(key)` - case-insensitive lookup returning the first header value and matched key (or `nil`)
- `rest.res:header_values(key)` - case-insensitive lookup returning a table of values and matched key (or `nil`)
- `rest.res:cookie(name)` - get the value of a response cookie by name (and a second return value with cookie attributes when set via `Set-Cookie`)
- `rest.res:json()` - the body, decoded from json

### SQLite

`sqlite.open(path)` opens (or creates) a sqlite database. The path is relative to the working directory, like `read()` and `require()`, and `":memory:"` is an in-memory one. A database is opened once per path and shared by every script that opens it (ex. every request of a server), so open it wherever it's needed. Files use WAL mode with a 5s busy timeout, so readers don't block the writer and concurrent writers wait their turn. The driver is pure go, so it's in every build except wasm (where `sqlite.open` errors).

```lua
local db = sqlite.open("data/app.db")

-- exec runs statements (several at once without params), returns { changes, last_id }
db:exec([[
  create table if not exists users (id integer primary key, name text not null, admin integer);
  create index if not exists users_name on users (name);
]])
local res = db:exec("insert into users (name, admin) values (?, ?)", "alice", true)
print(res.last_id)

-- params: positional (`?`) as args or one list, or named (`:name`) as one table
db:exec("insert into users (name) values (?)", { "bob" })
db:exec("update users set admin = :admin where name = :name", { name = "bob", admin = false })

-- query returns a list of rows (column name -> value), row the first one or nil
for _, u in ipairs(db:query("select * from users where admin = ?", 1)) do
  print(u.id, u.name)
end
local n = db:row("select count(*) as n from users").n

-- tx commits when fn returns (and returns what it returned),
-- or rolls back and re-raises if it errors
db:tx(function(tx)
  tx:exec("insert into users (name) values (?)", "carol")
  tx:exec("insert into users (name) values (?)", "dave")
end)
```

- Params can be nil, booleans (stored as 1 / 0), numbers (whole numbers are integers), or strings. Tables are an error: `json.encode` them into a text column.
- In rows, NULL columns are nil (absent), integers and reals are numbers, and text and blobs are strings.
- SQL errors raise lua errors (`sqlite: ...`), so use `pcall` to handle them.
- Call methods with a colon (`db:exec`, not `db.exec`).

### ctx

`ctx` is for passing values between requests: scripts set them in `rest.ctx`, and the requests after that can use them, in HCL as `ctx.<key>` or in their own scripts. One use case is to authenticate in the first request block and use the returned auth token in the next request block.

```hcl
request "auth" {
    // ...
    after = <<LUA
        rest.ctx.auth = json.decode(rest.res.body).token
    LUA
}
request "get status" {
    // ...
    bearer_token = ctx.auth
    after = <<LUA
        rest.ctx.one_status = json.decode(rest.res.body).status
    LUA
}
request "forward status" {
    // ...
    body = { "status": ctx.one_status }
}
```

`ctx.<key>` is an error if it isn't set, before the request is sent, which is what you want for something like a token. Use `ctx::try("key", default)` only when the request makes sense without the value.

It lasts as long as what's being run: the whole file, one test, or a `cli` session. On a server, it's one request (see [SERVER.md](SERVER.md#middleware)).

Only data gets to other requests: strings, numbers, booleans, and tables (a function in `rest.ctx` stays in the script that set it).

`exports` is the old name of `ctx`, and still works: `rest.exports` is the same table as `rest.ctx`, and `exports.<key>` the same value as `ctx.<key>`.

An example of using more complicated hooks can be found [here](https://github.com/taybart/search)

### Running requests from lua (`rest.request`)

`rest.request(label [, ctx])` (or a block index, `rest.request(0)`) runs a request block from lua: in a `cli` block, and in a server's handlers, pages, middleware, jobs, and `setup` (see [SERVER.md](SERVER.md#requests-restrequest)). The values passed in `ctx` are set in `rest.ctx` first, so the block can use them, and it runs like `rest -l` does (`expect`, then the `after` hook, and what the hook sets in `rest.ctx` is set in the caller's too, replacing a value with the same name). It returns the response (like `rest.res`, with `status`, `headers`, `body`, `cookies`, and `:json()`), or `nil` and an error for a network error, a `timeout`, a failed `expect`, or `fail()` in the after hook. If the after hook `return`s something, that's returned instead, so a block can post process its response in one place, for everything that uses it (values are copied out of the hook as data: strings, numbers, booleans, and tables; hooks without a `return`, like `lib.*`, return the response). Note that a block with an after hook only checks its `expect` if the hook does (`lib.expected`), like when it's run with `-l`. Blocks with `skip = true` (and skipped imports) can be run this way, so a file can be a library of requests.

A block with `cache = "5m"` (any duration) keeps its successful (2xx) responses for that long, when it's run with `rest.request` (running a file, or `-l`, always sends requests). Responses are keyed by everything that's sent (method, url, query, headers, cookies, and body), so `rest.request('item', { id = 1 })` and `{ id = 2 }` are cached separately, and concurrent requests for the same missing response share one request. `expect` and the `after` hook still run every time, on the cached response. A server shares its cache between requests, and keeps up to 1000 responses. A cached response's `:json()` is decoded once and shared by everything that uses it (ex. every page of a server), so it's read-only: changing it is an error (`attempt to modify a read-only table`), copy what you need to change.

```hcl
request "item" {
  # runs on its own too (rest -f hn.rest -l item), with id 8863
  url    = "https://api.hackerwebapp.com/item/${ctx::try("id", 8863)}"
  expect = 200
  after  = [lib.expected, <<-MIDNIGHT
    local item = rest.res:json()
    return { title = item.title, url = item.url || "/post/{item.id}" }
  MIDNIGHT
  ]
}

cli {
  fn = <<-MIDNIGHT
    local item, err = rest.request('item', { id = cli.id })
    print(err || item.title)
  MIDNIGHT
}
```

## Tests

A `test` block runs requests by label in the order you give, so a file can hold a suite of flows. Run them with `-T` (every test, in file order) or `-T NAME` (one test). A plain `rest -f` ignores test blocks.

```hcl
imports = ["./lib.rest"] # with namespace_imports = true

request "create cart" { ... }
request "add item"    { ... }
request "delete cart" { ... }

# costs money, so it's left out of `rest -f` and only runs when a test names it
request "real charge" {
  skip = true
  ...
}

test "checkout" {
  order   = ["lib::login", "create cart", "add item", "real charge"]
  cleanup = ["delete cart"] # runs even when a step fails
}
```

```
$ rest -f shop.rest -T
=== checkout
  ✓ lib::login
  ✓ create cart
  ✗ add item: request(add item): unexpected status code 201 != 400
  ↺ delete cart
FAIL checkout (2/4)
```

- Each test starts with an empty `ctx` and its own cookies. Steps in a test share them, so a test that needs a login lists the login step itself.
- `ctx = { ... }` seeds a test's `ctx` before its first step, so one set of requests can run with different inputs. Values can be any HCL value (`locals`, `env()` and functions work), and steps can overwrite them.

  ```hcl
  test "revive Frank" {
    ctx   = { payload = { method = "admin", args = { op = "revive", who = "Frank" } } }
    order   = ["login", "bots", "rpc"] # rpc has body = ctx.payload
  }
  ```
- A step fails on a request error, an `expect` mismatch, or `fail()` in its `after` hook. In a test, `expect` is checked even when the request has an `after` hook (the hook still runs, so its output shows). The test stops at the first failing step, runs `cleanup`, and the next test runs. `rest` exits non-zero if any test failed.
- Steps can name requests with `skip = true` and imported requests. `skip` only leaves a request out of a whole-file run.
- A label can appear more than once in `order`.
- Labels are checked when the test runs, before any of its requests are sent. A test that names a missing request doesn't stop the file's requests from running with `rest -f`.
- Only the file's own tests run. Tests in imported files are ignored.
- `--list` lists tests after requests, as `test "NAME"`.

## Sockets

You can also run a websocket client with a "playbook" of messages either in a REPL or by setting a run order with an inter-message delay.

```sh
$ rest -f api.rest -S # REPL
> ping
< pong
>
$ rest -f api.rest -S run # run in order defined
running playbook ["ping", "subscribe", "post", "noop"]
...
$ rest -f api.rest -S ping # run one off playbook message
< pong
```

```hcl
locals {
    channel = "#general"
    msg = <<JSON
    {"msg": "{{$0}}"}
    JSON
    post = <<JSON
    {
        "msg": "post",
        "channel": "#general",
        "content": "{{.content}}"
    }
    JSON
}
socket {
  no_special_cmds = true # don't reserve "quit" and "exit" commands
  url = "ws://localhost:8080"
  run = {
    delay = "100ms"
    order = ["ping", "subscribe", "post", "noop"] # noop can be used to wait for an answer
  }
  playbook = {
    ping = btmpl(locals.msg, ["ping"]) // {"msg": "ping"}
    subscribe = {msg: "sub", channel: locals.channel }
    post = tmpl(locals.post, { content = "hello everyone!" }) // { "msg": "post", "channel": "#general", "content": "hello everyone!" }
    }
  }
}
```

### Raw text frames

Playbook entries are JSON encoded by default, so a plain string arrives on the wire
with its quotes (`hi = "hello"` sends `"hello"`). Protocols with a plaintext
handshake or line protocol need the bytes as written, wrap those in `raw()`:

```hcl
locals {
  token = env("TOKEN")
}
socket {
  url = "wss://host/ws"
  run = {
    delay = "2s"
    order = ["connect", "noop"]
  }
  playbook = {
    connect = raw("CONNECT ${locals.token}")        # sends: CONNECT eyJhbGciOi...
    sub     = { msg = "sub", channel = "#general" } # sends: {"channel":"#general","msg":"sub"}
  }
}
```

Interpolation and the template helpers still resolve first, `raw()` only changes how
the result is encoded. This works the same for `-S run`, `-S <entry>` and the REPL.

`headers` are `"Name: value"` strings (`headers = ["Authorization: Bearer ${env("TOKEN")}"]`).

### Sockets in a `cli` (`rest.socket`)

A [`cli`](#cli-block) can open websockets with `rest.socket()`, and then send whatever it wants on them:

- `rest.socket()` connects to the file's `socket` block (its url, origin, headers, cookies and playbook). The block is read when it's called, so it can use [`ctx`](#ctx), like a token a login set.
- `rest.socket("ws://host/ws")` connects to a url.
- `rest.socket({ url, origin, headers = { Name = "value" }, print = true })`: without `url`, it's the socket block with these options. With `print = true`, messages are printed as they arrive (like `rest -S`), instead of being kept for `recv`.

It returns the socket, or `nil` and an error if it can't connect. The socket has:

- `ws:send(payload)` sends a string as is, or a table as json.
- `ws:run(entry)` sends a playbook entry, and `ws:run()` sends the block's `run` order (with its delay).
- `ws:recv([timeout])` returns the next message as a string (`json.decode` it if you need to), waiting up to `timeout` seconds, or forever without one. If nothing arrived it returns `nil, "timeout"`, and if the connection closed, `nil` and why (`"closed: 4000 done"`). Messages that arrived before it closed are still returned first.
- `ws:close()`. Sockets that are still open are closed when the `cli` ends.

`send` and `run` return `true`, or `nil` and an error (for example `"closed: 1006 ..."`, or a playbook entry that doesn't exist).

```hcl
request "login" {
  url    = "https://host/login"
  method = "POST"
  after  = <<MN
    rest.ctx.token = json.decode(rest.res.body).token
  MN
}

socket {
  url     = "wss://host/ws"
  headers = ["Authorization: Bearer ${ctx.token}"]
  playbook = {
    sub = { msg = "sub", channel = "#general" }
  }
}

cli {
  fn = <<MN
    rest.label("login")
    ws = assert(rest.socket({ print = true }))
    ws:run("sub")
    rest.loop()
  MN
  # each line is sent as is, or a playbook entry with "!name"
  loop = <<MN
    if input == "quit" { break }
    local entry = input:match("^!(.+)$")
    local ok, err
    if entry { ok, err = ws:run(entry) } else { ok, err = ws:send(input) }
    if !ok { print(err) }
  MN
}
```

## Export to a different language

Requests can be exported as code snippets using the cli. Use `-l`/`-b` to export a single request, otherwise every request in the file is exported in order. Like running a file, requests marked `skip = true` (or imported with `skip_imported`) are left out, and asking for one with `-l`/`-b` is an error.

```sh
$ rest -f api.rest -e ls # list built-in exports
curl
go
js
postman
openapi
systemd
$ rest -f api.rest -e curl -l login
# login
curl -X POST 'http://localhost:8080/login' \
  -H 'Content-Type: application/json' \
  --data-raw '{"user":"me"}'
```

To go the other way, `rest -i spec.json` scaffolds requests (and a test server) from an OpenAPI spec, see [SERVER.md](SERVER.md#importing-an-openapi-spec). `systemd` writes a template unit that runs `server` blocks as services, see [SERVER.md](SERVER.md#running-as-a-service).

`postman` writes the requests as a Postman v2.1 collection, and `expect` blocks become tests in each request's Tests tab:

- the status, and headers (exact values and `is("regex:...")`, other matchers just check the header is there)
- the body, as a JSON schema check (`pm.response.to.have.jsonSchema(...)`), so a failure names the field, `data.tags[0].name should be string`
- schemas used from a [`schemas`](#schemas) block are defined once in a collection-level script and referenced by name, so a test reads `pm.response.to.have.jsonSchema(schemas.pet)`

A collection can't hold schemas any other way. To see them as schemas in a Postman workspace, import the OpenAPI export, which keeps the same names (see below). `openapi` describes the `server` block instead of requests, see [SERVER.md](SERVER.md#exporting-an-openapi-spec).

Snippets contain fully evaluated values: `locals`, `env()`, auth (`basic_auth`/`bearer_token` become an `Authorization` header) and `query` (merged into the url) are all resolved. `after` hooks are not exported. `config`'s `resolve` becomes `--connect-to` in `curl`, but `go` and `js` only get a comment about it, and `postman` leaves it out.

### Custom templates

`-e` also takes a path to a go [text/template](https://pkg.go.dev/text/template) file, which is rendered once per request:

```sh
rest -f api.rest -e ./httpie.sh.tmpl
```

```gotmpl
http {{.Method}} {{lit .URL}}{{range $k, $v := .Headers}} {{lit (printf "%s:%s" $k $v)}}{{end}}
```

Name the file `<name>.<lang>.tmpl` and `lit` writes any value as a correctly escaped literal in that language: strings, numbers, bools, maps and lists. Supported languages are `sh`, `go`, `js` and `lua`.

```gotmpl
{{/* harmony.lua.tmpl */}}
return fetch({
  url = {{lit .URL}},
  headers = {{lit .Headers}},
  body = {{lit .JSON "  "}},
})
```

- `{{lit .X}}` writes the literal on one line, `{{lit .X "  "}}` pretty prints it, starting continuation lines with the given indent so it lines up with the surrounding code.
- `{{ident .Label}}` turns a label into a camelCase identifier for function names.
- `sh` only has strings, so `lit` errors on a map or list there.
- `lua` can't represent json `null` (the key disappears) or tell `[]` from `{}`.
- A template without a language in its name still works, only `lit` will error.

Templates get the request split into parts, so they can use native features of the target (`curl -u`, python `params=`/`auth=`, ...), plus a combined `.URL` and `.Headers` that match exactly what rest would send:

| field | |
| --- | --- |
| `.Label`, `.Method`, `.Body`, `.Cookies` | |
| `.URL` | `.BaseURL` + `.Query`, the url rest sends |
| `.BaseURL` | url without the query string |
| `.Query` | [url.Values](https://pkg.go.dev/net/url#Values), params written inline in the url merged with `query` (`query` wins). `{{.Query.Get "id"}}`, `{{.Query.Encode}}` |
| `.Headers` | `.RequestHeaders` + `Authorization`, `User-Agent` and `Cookie`, the headers rest sends |
| `.RequestHeaders` | headers as written in the rest file |
| `.Auth` | `.Auth.Type` (`""`, `"basic"`, `"bearer"`), `.Auth.User`, `.Auth.Password`, `.Auth.Token` |
| `.UserAgent` | only set when `config` changes it from the default |
| `.Resolve` | `address:port` to connect to, only set when `config`'s `resolve` has the url's host |
| `.CookieHeader` | `.Cookies` as a `Cookie` header value |
| `.IsJSON` | body is valid json with a json `Content-Type` |
| `.JSON` | the body parsed into maps/lists for `lit`, empty when it isn't json |
| `.Expect` | `.Expect.Status`, `.Expect.Headers`, `.Expect.Body` |

Missing map keys render as an empty string, e.g. `{{.Headers.Authorization}}`. See the [built-in templates](../exports/templates/builtin) for more examples.

## CLI Block

The `cli` block turns a rest file into an interactive command-line tool. When a file contains a `cli` block and is run without `-b`, `-l`, `-e`, `-S`, or `--list`, rest will start a Lua REPL instead of executing requests directly.

```hcl
cli {
  # required without fn: lua code to run in a loop until it breaks or errors (more below)
  loop = <<LUA
    print("Hello from the CLI!")
    break
  LUA

  # required without loop: runs instead of loop (call rest.loop() from fn to enter the loop)
  fn = <<LUA
    if cli.loud then -- loud is a boolean defined below
        print(("Hello %s from the cli!"):format(cli.name or "world")) -- name is a flag defined below
    end
  LUA

  # optional: printed by -h / --help (above the flags) and fail.usage(), as is
  usage = "usage: mycli.rest [--loud] --name <name>"

  # optional: define custom flags that can be passed on the command line
  flags = {
    name = {
      desc = "A name to greet"
      short = "n"
      required = true
    }
    loud = {
      desc = "Enable loud mode"
      short = "l"
      bool = true
    }
    dir = {
      desc = "The directory to work in"
      short = "d"
      default = env("PWD")
    }
  }
}
```

### CLI Flags

Flags defined in the `cli` block can be passed on the command line just like built-in flags (using `github.com/taybart/args`). Passing `-h` or `--help` prints the block's `usage` and the description of all its declared flags, and the `fn` doesn't run.

Flags are exposed to the Lua loop/fn as fields on the global `cli` table, typed by kind: string flags are Lua strings, bool flags are real Lua booleans. Keys are the flags' literal HCL names, so hyphenated flags must be indexed as strings in Lua: a `list-dir` flag is `cli["list-dir"]` (writing `cli.list-dir` would parse as subtraction).

Each flag supports:
- `desc` - Help description shown on `-h` / `--help`
- `short` - Short flag alias (e.g. `short = "d"` for `-d`)
- `bool` - Boolean flag (`true` / `false`)
- `default` - Default string value when not passed
- `required` - Require the flag to be set (`true` / `false`)

```sh
# pass a string flag
rest -f mycli.rest --name Alice

# pass a bool flag
rest -f mycli.rest --loud

# print help for the cli block's flags
rest -f mycli.rest -h
```

Inside the Lua loop:

```lua
print("Hello, " .. (cli.name or "world") .. "!")
if cli.loud then
  print("LOUD MODE")
end

-- Remaining positional arguments are available on cli.rest (1-indexed table)
-- and can be joined into a string with cli.rest:string() (defaults to " " separator)
local query = cli.rest:string() -- or cli.rest:string(",") or tostring(cli.rest)
```

**Usage and failing:** `usage` is on the `cli` table too (`cli.usage`). `fail(msg [, code])` stops the `fn` with `msg` and exits with `code` (`1` by default), and `fail.usage([msg])` stops it with `msg` (if given) followed by the usage, exiting `2`:

```hcl
cli {
  usage = "usage: champ.rest [show|heal] <champ>"
  fn = <<MIDNIGHT
    local op, who = cli.rest[1], cli.rest[2]
    if op == 'help' { print(cli.usage); return }
    if !who { fail.usage('no champ given') }
    local res, err = rest.request('champ', { who = who })
    if err { fail("couldn't get {who}: {err}") }
  MIDNIGHT
}
```

**Disabling built-in rest flags (`no_flags`):** By default, flag names and short flags must not conflict with any built-in rest flags (e.g., `file`/`f`, `block`/`b`, `label`/`l`, `dir`/`d`, `serve`/`s`, etc.). To disable rest's built-in CLI flags for a file so your `cli` block can freely use any flag names or short flags, set `no_flags = true` in the `config` block (pass `--flags` on the command line to override `no_flags` and use standard `rest` flags like `-l` or `-b`):

```hcl
config {
  no_flags = true
}
```

### Flag Defaults

A string flag can declare a `default`, which is used when the flag is not passed on the command line:

```hcl
flags = {
  dir = {
    desc = "The directory to operate on"
    default = env("PWD")
  }
}
```

- The default is evaluated like the rest of the file, so `env()` and interpolation (e.g. `"${locals.dir}"`) work.
- A defaulted flag is **always** present on the Lua `cli` table. Without a default, an unset flag is `nil`, so `if cli.dir then` distinguishes "user passed it" from "fell back" — a defaulted flag can't tell you that.
- Defaults are Lua-side only: they don't reach the HCL context. To use a flag value in a request with an HCL-side fallback, set it in `rest.ctx` and read it with `ctx::try` — see [ctx](#ctx).
- Bool flags ignore `default` and are exposed as real Lua booleans: `--loud` → `true`, `--loud=false` → `false`, not passed → `nil`.

### CLI Loop

The `loop` field contains Lua code that runs in a `while true do ... end` loop. For each iteration, `rest` reads a line into the `input` variable (stopping on EOF) and provides a `::continue::` label at the end of the loop.

When both `fn` and `loop` are defined, `fn` runs first as an override. From inside `fn`, you can run one-off setup or flag checks and call `rest.loop()` to enter the defined `loop`.

```hcl
cli {
  fn = <<LUA
    history = {}
    rest.loop()
  LUA
  loop = <<LUA
    if input == "quit" then
      break -- quit the loop
    end
    if input == "skip" then
      goto continue -- jump past the rest of the loop and restart
    end
    table.insert(history, input)
    print("You said: " .. input)
  LUA
}
```

#### Custom Prompt

You can customize the REPL prompt by setting the global `PROMPT` variable (for example in `fn` before calling `rest.loop()`, or dynamically inside `loop`). This is useful for showing state like the current mode or context.

```hcl
cli {
  fn = <<LUA
    PROMPT = "myapp> "
    rest.loop()
  LUA
  loop = <<LUA
    -- input is automatically read using the custom prompt
    print("got: " .. input)
  LUA
}
```

### Full Example

```hcl
cli {
  flags = {
    id = {
      desc = "User ID"
      bool = false
    }
  }
  fn = <<LUA
    conversation = {}
    rest.loop()
  LUA
  loop = <<LUA
    if input == 'echo' then
      inspect.print(conversation)
      goto continue
    end
    table.insert(conversation, { role = 'user', content = input })
    rest.ctx.conversation = json.encode(conversation)
    rest.label('completions')
    table.insert(conversation, { role = 'assistant', content = rest.ctx.response })
    print(rest.ctx.response)
  LUA
}

request "completions" {
  url = "https://api.example.com/v1/chat/completions"
  method = "POST"
  headers = { "Content-Type" = "application/json" }
  body = {
    model = "gpt-4"
    messages: json::dec(ctx::try("conversation", env("conversation")))
  }
}
```
