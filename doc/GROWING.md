# My project is too big for a rest file

It probably isn't, but part of it might be. You don't have to choose between a
`.rest` file and a "real" app:

1. **Prototype** all of it with rest: requests, a server, pages, sqlite.
2. **Find where it's lacking**, by measuring.
3. **Write that part in Go**, and keep the rest of it.

rest is a Go library too, so your program runs the same `.rest` file, and gives
its scripts Go functions. Routes, pages, websockets, and requests don't change.

- [1. Prototype](#1-prototype)
- [2. Find where it's lacking](#2-find-where-its-lacking)
- [3. Move it to Go](#3-move-it-to-go)
- [What to move](#what-to-move)
- [A real one](#a-real-one)
- [When to leave rest](#when-to-leave-rest)

The code here is in [examples/growing](examples/growing): a map of where
taxi drivers pick people up, from 200,000 rows.

```sh
cd doc/examples/growing && go run .
# http://localhost:18080/prototype?driver=7 and http://localhost:18080/?driver=7
```

## 1. Prototype

Write the obvious version. You don't know yet what the project is, and changing a
page is saving a file (`rest -s -f . --dev`).

One thing makes the rest of this guide easy: **put work in modules, and keep pages
to showing the result.** The page here takes a list of counts. It doesn't know where
they're from:

```midnight
local grid = require('grid')
local Map = require('map')
return <Map grid={grid.pickups(driver, 12)}/>
```

[`grid.mn`](examples/growing/grid.mn) reads the rows, decodes them, and counts:

```midnight
for _, r in ipairs(db:query("select at from pickups where driver = ?", driver)) {
  local [x, y, hour] = json.decode(r.at)
  if hour < before {
    local cell = math.floor(y * SIZE / CITY) * SIZE + math.floor(x * SIZE / CITY) + 1
    out[cell] += 1
  }
}
```

## 2. Find where it's lacking

Something is slow, or too big, or can't be done from a script. Before writing any
Go, find out which one, and try the cheap fixes:

| What's wrong | Try first |
|---|---|
| A slow query | An index, or doing more of the work in sql |
| The same slow page for everyone | `cache` and `stale` on the handler ([Caching pages](PAGES.md#caching-pages-cache)) |
| Waiting for other servers | `cache` on the request, `rest.request_async` |
| One slow part of a page | `<Loading>` ([Slow pages](PAGES.md#slow-pages-loading)) |
| Slow work that doesn't have to be in a request | A [`job`](SERVER.md#jobs-job) that saves its result |

What's left is what Go is for:

- **Scripts going over a lot of rows**, for a different answer each time, so it
  can't be cached.
- **Things scripts don't have**: compression, binary formats, a Go library.
- **Work that should use every core**.

## 3. Move it to Go

Write the function in a normal package, which doesn't know about rest
([`pickups/pickups.go`](examples/growing/pickups/pickups.go)):

```go
func Grid(ctx context.Context, db *sql.DB, driver, before int) ([]int, error)
```

Then give it to the scripts, and run the file
([`main.go`](examples/growing/main.go)):

```go
restlua.LuaFuncs("app.pickups", map[string]lua.LGFunction{
	"pickups": func(l *lua.LState) int {
		grid, err := pickups.Grid(restlua.Context(l), db, l.CheckInt(1), l.CheckInt(2))
		if err != nil {
			l.RaiseError("pickups: %s", err)
		}
		out := l.CreateTable(len(grid), 0)
		for _, n := range grid {
			out.Append(lua.LNumber(n))
		}
		l.Push(out)
		return 1
	},
})
r, err := rest.NewFile("server.rest")
if err != nil {
	log.Fatal(err)
}
log.Fatal(r.RunServer())
```

It takes the same arguments and returns the same thing, so the page changes by one
line:

```diff
-local grid = require('grid')
+local grid = require('app.pickups')
```

See [Go functions](SERVER.md#go-functions-restlualuafuncs) for the details.

**The prototype is your test.** It's slow, but you know it's right. Keep it until
both give the same answer on real data
([`main_test.go`](examples/growing/main_test.go) compares the pages), then delete it.

**Measure again.** The whole page, on an M5:

| Rows per page | midnight | Go |
|---|---|---|
| 2,000 | 3.6ms | 2.7ms |
| 20,000 | 24ms | 13ms |

At 2,000 rows this wasn't worth doing. At 20,000 it's twice as fast, but look at
what's left: almost all of Go's 13ms is reading rows and decoding their json. The next
thing to fix is how the data is stored, not the code. That's common, and it's also
something Go is good at.

## What to move

| Keep in the `.rest` file | Move to Go |
|---|---|
| Routes, middleware, websockets | Loops over a lot of data |
| Pages and markup | Formats: packing, compressing, parsing |
| Requests to other apis, and their caching | Long running or parallel work (crawlers, imports) |
| Simple queries | Math that's hard to follow, or to test, in a script |

- **Make few, big calls.** `pickups(driver, 12)` returns what the page shows. A function
  that's called for every row spends its time going between lua and Go.
- **One owner for each format.** When Go packs something, scripts should ask Go for
  what's in it, not read it too.
- **Move one thing at a time.** The site works after each step, so you can stop at
  any of them.

What it costs: you build and deploy a program instead of copying a folder. The plain
`rest` binary still runs the file, but it doesn't have your modules, so the pages that
use them fail there.

## A real one

This guide comes from a statistics site: a crawler for a public api (a `cli` file),
and a server with charts, comparisons, and live updates over websockets. All of it was
`.rest` files and midnight, on sqlite.

That was the right way to start. What it's *for* changed every few days, and most
problems along the way were fixed without leaving rest: indexes that hold every
column a query reads took one from 1.6s to 35ms, and polling became a websocket.

Then the database got to 13GB, growing by 0.4GB a day. Measuring what was in it:

- Most of it was lists of numbers, stored as json text.
- Long text ids were stored in five places, over 1GB of them.
- Packing and compressing each record's data took it from 31KB to about 10KB.

The ids only need a better schema. The packing needs a binary format, compression,
and a migration that checks millions of rows, so that's where Go comes in. The plan:

| | |
|---|---|
| Go | Storage format, migration, crawler, statistics that read thousands of records |
| rest | Every route and page, websockets, the server's requests to the api |

The other option was dropping data to stay small. Finding out what was lacking first
is what made that unnecessary.

## When to leave rest

If most of your routes only call Go, the `.rest` file isn't doing much. Use your own
router then, and keep the pages: midnight's
[`pages`](PAGES.md#pages-in-go-apps) package serves them from any Go app (without
rest's globals, like `rest.req` and `kv`).
