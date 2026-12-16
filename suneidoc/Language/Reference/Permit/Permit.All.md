<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.All

``` suneido
Permit.All()
```

Grants all permissions. Equivalent to:

```suneido
Permit.Table("*", "write")
Permit.Schema("update")
Permit.ServerEval("*")
```

This is typically used for administrators or developers.

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.Get](<Permit.Get.md>),
[Permit.None](<Permit.None.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Set](<Permit.Set.md>),
[Permit.Table](<Permit.Table.md>)
