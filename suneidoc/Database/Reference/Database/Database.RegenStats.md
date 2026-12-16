<div style="float:right"><span class="builtin">Builtin</span></div>

### Database.RegenStats

``` suneido
()
```

Regenerates the database statistics for the same set of columns. 
Statistics must already exist (from compacting with a busycols.txt).
This should be used if the data is changed substantially e.g. wiped out or generated.
It should not be necessary for normal production usage since it will be handled by compact.

**WARNING** This could be slow on a large database because it has to read the data.

See also: **Database.ClearStats**