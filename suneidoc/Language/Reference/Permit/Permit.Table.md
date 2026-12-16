<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.Table

``` suneido
Permit.Table(table, rights)
```

Sets the permissions for a table. The rights argument is one of:

|     |     |
| --- | --- |
| "" | no permissions |
| "read" | read-only |
| "write" | read/update/write/delete |

Each call replaces the rights previously set for that table. The rights apply to all access to the table, including queries and updates.

For example:

``` suneido
Permit.Table("tables", "read")
Permit.Table("customers", "write")
Permit.Table("invoices", "") // explicitly no access
```

Fallback rights can be supplied with `"*"`, for example:

`Permit.Table("*", "read")`

Otherwise, a table that has not been granted permissions is not accessible.
Tables created at runtime get full rights for the connection that created them.

Throws an exception if rights is not one of the allowed values.

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.All](<Permit.All.md>),
[Permit.Get](<Permit.Get.md>),
[Permit.None](<Permit.None.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Set](<Permit.Set.md>)
