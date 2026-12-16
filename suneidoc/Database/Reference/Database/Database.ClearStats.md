<div style="float:right"><span class="builtin">Builtin</span></div>

### Database.ClearStats

``` suneido
()
```

Clears the database statistics **from memory**.
Restarting will reload the statistics.
Primarily for testing so you can see what the query optimizer would do without stats.

See also: **Database.RegenStats**