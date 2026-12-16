<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.Get

``` suneido
Permit.Get() => perms
```

Returns the current permissions as an opaque value. Unlike the other Permit methods, Permit.Get can be called outside of **Auth**.

The returned value can be saved and later passed to [Permit.Set](<Permit.Set.md>) to re-use the same permissions. This can be used to remember the permissions associated with a user.

The value displays as "permissions" and should be treated as opaque (its contents are not accessible from Suneido code).


See also:
[Permit.All](<Permit.All.md>),
[Permit.None](<Permit.None.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Set](<Permit.Set.md>),
[Permit.Table](<Permit.Table.md>)
