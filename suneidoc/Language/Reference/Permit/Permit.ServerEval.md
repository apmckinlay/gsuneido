<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.ServerEval

``` suneido
Permit.ServerEval(name)
```

Adds name to the white-list of function names that are allowed with [ServerEval](<../ServerEval.md>).

Each call adds one name. Call it repeatedly to allow multiple functions.
Use `"*"` to allow all function names.

For example:

``` suneido
for name in Object("MyServerFunction", "QueryAll")
    Permit.ServerEval(name)
```

Unless a function name has been added to the white-list,
ServerEval will throw "ServerEval: not permitted: {name}".

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.All](<Permit.All.md>),
[Permit.Get](<Permit.Get.md>),
[Permit.None](<Permit.None.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.Set](<Permit.Set.md>),
[Permit.Table](<Permit.Table.md>)
