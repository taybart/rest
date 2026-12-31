# Pages

rest's server can also serve HTML apps written in [Midnight](https://github.com/taybart/midnight)
with midnight's markup (HTML-like elements, components, and scoped styles):
handlers that return HTML, interactive `page`s whose events run on the server,
and data fetched with the file's own `request` blocks.

The same pages can be served by any Go app, on any router, with midnight's
[`pages`](#pages-in-go-apps) package.

See [SERVER.md](SERVER.md) for the server itself (handlers, middleware, `kv`,
`setup`, ...), and midnight's [markup docs](https://github.com/taybart/midnight/blob/main/docs/MARKUP.md)
for the syntax and runtime.

- [Returning HTML](#returning-html)
- [Pages (`page`)](#pages-page)
- [Fetching data (`rest.request`)](#fetching-data-restrequest)
- [Slow pages (`<Loading>`)](#slow-pages-loading)
- [Caching pages (`cache`)](#caching-pages-cache)
- [Stateful handlers](#stateful-handlers)
- [Pages in Go apps](#pages-in-go-apps)

## Returning HTML

A handler (or middleware) can return a markup element instead of a response table:
it's rendered as an HTML document (`text/html`). Or use it as the body of a
response table, to also set the status, headers, or cookies.

```hcl
handler "GET" "/hello" {
  fn = <<-MIDNIGHT
    local name = rest.req:query('name') || 'stranger'
    return <html><body><h1>hello {name}</h1></body></html>
  MIDNIGHT
}
handler "GET" "/missing" {
  fn = <<-MIDNIGHT
    return { status = 404, body = <p>nothing here</p> }
  MIDNIGHT
}
```

See midnight's [markup docs](https://github.com/taybart/midnight/blob/main/docs/MARKUP.md)
for the syntax, components, `state`, and scoped styles (`css`).

## Pages (`page`)

A `page` is like `fn`, but returns a markup element that's served as an
interactive page: functions in `on*` attributes (`onclick`, `on:input`, ...)
run on the server when the event happens in the browser, and only the
components that changed are sent back (and morphed into the page, so inputs
keep focus).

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

local s = css({ count = { font_weight = 'bold' } })

local Counter = () -> {
  local st = state({ count = 0 })
  return <button onclick={() -> { st.count += 1 }}>
    clicked <span class={s.count}>{st.count}</span> times
  </button>
}

return (props) -> <html>
  <body>
    <h1>hello {props.name || 'stranger'}</h1>
    <Counter/>
    <form onsubmit={e -> { print(e.form.item) }}>
      <input name="item"/>
    </form>
  </body>
</html>
```

- Actions are POSTs to the page's own path (rest adds the route), so a page
  can't have its own `POST` handler on the same path. They run the page's
  middleware too.
- An action gets a summary of the event: `{ type, value, checked, key, form }`.
- Each page load gets its own lua state, kept for its actions (see [Stateful handlers](#stateful-handlers)). Module level variables are per page, `state` is per component.
- Pages without actions are static: no client script, and no state is kept.
- A page can also return a response table (ex. a redirect).
- Static files (css, images, ...) can be served next to pages with the
  server's `directory`: it serves whatever no handler matches (so use
  `"/{$}"` for a page at the root, `"/"` matches everything).
- Changes to required `.mn` files show up on the next page load (the
  `.rest` file itself needs a restart).

## Fetching data (`rest.request`)

Pages get data by running the file's `request` blocks (including imported
ones) with `rest.request(label [, ctx])` (or a block index), so the requests
an app makes are defined, run, tested, and exported like any others (see
[CLIENT.md](CLIENT.md#running-requests-from-lua-restrequest) for what it does
and returns). A block's `after` hook can post process its response: what it
returns is what `rest.request` returns.

```hcl
# hn.rest: runs on its own too (rest -f hn.rest -l item)
request "item" {
  url    = "https://api.hackerwebapp.com/item/${ctx::try("id", 8863)}"
  expect = 200
  after  = [lib.expected, <<-MIDNIGHT
    local item = rest.res:json()
    return { title = item.title, url = item.url || "/post/{item.id}" }
  MIDNIGHT
  ]
}
```

```hcl
# server.rest
imports = ["./hn.rest"]
config {
  skip_imported     = true
  namespace_imports = true
}

server {
  handler "GET" "/post/{id}" {
    page = <<-MIDNIGHT
      local Post = require('post')
      local item = assert(rest.request('hn::item', { id = rest.req:path_value('id') }))
      return <Post item={item}/>
    MIDNIGHT
  }
}
```

- **Where to fetch**: a component runs on every render (after every action),
  so fetch in the page script (once per page load) or in actions (to refresh),
  and pass what was fetched to components as props. If a component has to
  fetch, keep it in its `state`: `if !s.item { s.item = rest.request(...) }`.
- **At the same time**: `rest.request_async` takes the same arguments, but returns
  right away, so a page can have several requests running. `:await()` waits for
  one, and returns what `rest.request` would (again, if it's called again).
  `:ready()` is whether it's done.

  ```midnight
  local item, news = rest.request_async('hn::item', { id = id }), rest.request_async('hn::frontpage')
  local res = assert(item:await())
  ```

  - Start them at the top of the page, and `await` them in the components that use
    them (ex. in a `<Loading>`).
  - Identical `GET`s (method, url, headers, cookies, and body) running at the same
    time are sent once, also for different visitors, and each caller gets the
    response (or the error). For `rest.request`, `cache` does that.
  - It gets a copy of `rest.ctx` when it starts. What its `after` hook sets is in
    `rest.ctx` after the first `await`.
  - What's still running when the script (or page) is done is cancelled, so always
    `await` a request that has to finish.
- **`ctx`**: `rest.ctx` is what request blocks see as `ctx`. Each request has
  its own (so requests running at the same time don't see each other's),
  starting from what `setup` set (ex. a token it got at startup, see
  [SERVER.md](SERVER.md#seeding-state-kv-and-setup)). Each action is a new
  request too, so for something from the page load (ex. a token), keep it in a
  local and pass it: `rest.request('items', { token = token })`. Or set it in
  middleware, which runs for actions too.
- **Cookies**: the server doesn't keep cookies from responses (they'd be
  shared between its users).
- **Caching**: `cache = "5m"` on a request block keeps its responses (by
  url, headers, etc.) for every page that requests them, so a popular page
  doesn't make a request per view (see
  [CLIENT.md](CLIENT.md#running-requests-from-lua-restrequest)). A cached
  response's `:json()` is decoded once and shared (read-only) by every page,
  instead of each page keeping its own copy.

## Slow pages (`<Loading>`)

A page is sent once all of it is rendered, so one that waits for an api shows
nothing until then. With `<Loading>`, the rest of the page is shown right away,
with a fallback for the slow part. `<Errored>` shows a fallback if it fails:

```midnight
local { Loading, Errored, map } = require('midnight.markup')

local Stories = () -> {
  local stories = assert(rest.request('hn::frontpage')):json()
  return <ul>{map(stories, (s) -> <li>{s.title}</li>)}</ul>
}

return <html><body>
  <h1>news</h1>
  <Errored fallback={<p>hacker news is down</p>}>
    <Loading fallback={<p>loading...</p>}><Stories/></Loading>
  </Errored>
</body></html>
```

- The request has to be in a component in the `<Loading>`, not at the top of the
  page's script.
- `rest.request` returns its errors, `assert` makes them something `<Errored>` can
  handle. Without `expect = 200` on the request, a `500` isn't an error.
- If it's ready within 50ms (ex. a cached request), the page is sent whole.
- The `<head>` is sent first, so it can't have anything from the slow part (ex. an
  `og:title`).
- Only browsers loading the page get it in parts (over https, or from localhost).
  Crawlers, `curl`, static exports, etc. get the whole page.
- Errors that `<Errored>` handled are logged, and that page isn't cached.
- Interactive pages are always sent whole.

## Caching pages (`cache`)

A page (or `fn`) that's the same for every visitor can be rendered once and
served from memory, with `cache` on its handler:

```hcl
handler "GET" "/hn/post/{id}" {
  page  = read("src/pages/post.mn")
  cache = "1m"
}
```

- Responses are kept by path and query (and the request headers listed in
  `vary = ["Accept-Language"]`), so `cache` is a promise that the page only
  depends on those. rest can't tell: a script can read cookies, `kv`, the
  time, ... Don't cache pages that show something per visitor.
- `cache_query = ["page"]` lists the only query params the handler uses (`[]` for
  none). Others are removed from the request, also for the script and middleware, so
  a crawler's made up ones (`?x=1`) get the cached page instead of rendering it again.
- Only `200`s are kept, not responses that set cookies, and not interactive
  pages (each one is for one visitor's state; a warning is logged).
- Middleware still runs for cached responses (ex. auth).
- Responses get `Cache-Control: public, max-age=<ttl>` (unless the handler
  sets its own), so a CDN or proxy in front of rest can cache them too.
  `browser_cache = "5m"` sends a different max-age, and `"0s"` sends
  `no-cache`. Browsers can't be told to forget a page, so for a long `cache`
  (the server's is cleared on restart, ex. a deploy) keep `browser_cache`
  short.
- `stale = "24h"` keeps a page for that long after `cache`, to show while a new
  one is made: browsers show the old page right away, and its content is replaced
  once the new one is ready, without a reload.
  - Scroll, focus, and selections are kept. Content can still move, and scripts in
    the new body don't run.
  - If the new page fails (an error, an `<Errored>` fallback, or anything but a
    `200`), the old one stays, and it's tried again after 10s. So a page stays up
    while an api it uses is down.
  - Anything that isn't a browser loading the page (crawlers, `curl`, a `fn`'s
    json, ...) waits for the new one, for up to 10s, and then gets the old one.
  - Refreshes run the middleware again (pages can use what it sets in
    `rest.ctx`), so one that counts requests counts those too. A refresh can take
    up to a minute.
- Durations go up to hours (`"2400h"` for 100 days), there's no `d`.
- It stacks with `cache` on request blocks: a page cached for 1m showing data
  cached for 5m can be up to 6m old.
- Only for `GET` handlers with `fn` or `page`, and not `stateful` ones.

## Stateful handlers

`stateful = true` keeps a handler's lua state between requests (globals,
required modules, closures). A request without a state id gets a new state, whose
id is `rest.state`; requests that send it back in the `X-Midnight-State` header
reuse it (one request at a time). Pages are stateful automatically.

States cost memory (roughly 0.3-2MB each, depending on what's loaded), so the
server keeps at most `max_states` (default 1000, the least recently used is
closed to make room), and closes states unused for `state_ttl` (default 30m).
A request for a closed (or unknown) state gets a `410`, which makes a page
reload itself.

## Pages in Go apps

Go apps can serve `.mn` pages with midnight's
[`pages`](https://github.com/taybart/midnight/blob/main/docs/PAGES.md) package
(any router, Go functions as modules, embedded files, ...). rest's server is
built on the same pieces (its state store, mounting, and response mapping).
In a Go app, page scripts only get midnight's stdlib, not rest's (`rest.req`,
`rest.request`, `json`, ...): the app passes data in as props and Go
functions instead.

To keep rest's globals (and the `.rest` file), run rest's server from Go instead, with
[Go functions as modules](SERVER.md#go-functions-restlualuafuncs).
