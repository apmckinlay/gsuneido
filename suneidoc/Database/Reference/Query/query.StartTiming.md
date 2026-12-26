<div style="float:right"><span class="builtin">Builtin</span></div>

#### query.StartTiming

``` suneido
()
```

Turns on timing for the query. This is off by default because it slows down reading. The results are the `tget` and `tgetself` properties from [query.Tree](<query.Tree.md>)

Only rows read after calling StartTiming are included. Calling it again has no effect, it does not reset the times.

For example:

``` suneido
WithQuery(query)
    {|q|
    q.StartTiming()
    while false isnt q.Next()
        { }
    tree = q.Tree()
    Print(tree.tget)
    }
```

**Note**: Timing only works on amd64 and arm64. On other architectures the times will be zero.

**Note**: The times are in ticks of a CPU counter, not in seconds. The length of a tick depends on the architecture and the machine, so only compare times from the same machine.

**Note**: StartTiming is not supported from a client.