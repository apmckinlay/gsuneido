<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.Schema

``` suneido
Permit.Schema(rights)
```

Sets the permissions for schema modifications (create, alter, ensure, and drop tables, columns, and indexes). The rights argument is one of:

|     |     |
| --- | --- |
| "" | no schema permissions |
| "create" | allows creating tables and columns |
| "update" | allows any schema modifications (includes create) |

Each call replaces any previously set schema rights.

Throws an exception if rights is not one of the allowed values.

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.All](<Permit.All.md>),
[Permit.Get](<Permit.Get.md>),
[Permit.None](<Permit.None.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Set](<Permit.Set.md>),
[Permit.Table](<Permit.Table.md>)
