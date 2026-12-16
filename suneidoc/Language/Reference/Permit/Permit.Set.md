<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.Set

``` suneido
Permit.Set(perms)
```

Replaces the permissions with a previously saved set of permissions, as returned by [Permit.Get](<Permit.Get.md>).

This is useful when a permission set has already been determined, for example when logging in with a token. Rather than rebuilding the permissions method by method, the saved set is applied in one step:

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.All](<Permit.All.md>),
[Permit.Get](<Permit.Get.md>),
[Permit.None](<Permit.None.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Table](<Permit.Table.md>)
