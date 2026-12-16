<div style="float:right"><span class="builtin">Builtin</span></div>

#### Permit.None

``` suneido
Permit.None()
```

Removes all permissions: no tables, no schema modification, and no functions allowed for [ServerEval](<../ServerEval.md>).

The most common use is to discard temporary permissions that were granted while verifying a user. For example:

``` suneido
function (user, password)
    {
    Permit.Table("users", "read") // temporary, to check the password
    if not Query1("users", :user, passhash: PassHash(user, password))
        return false
    Permit.None() // clear temporary grants
    Permit.Table("tables", "read")
    return true
    }
```

Can only be called from the **Auth** function via [Database.Auth](<../../../Database/Reference/Database/Database.Auth.md>).


See also:
[Permit.All](<Permit.All.md>),
[Permit.Get](<Permit.Get.md>),
[Permit.Schema](<Permit.Schema.md>),
[Permit.ServerEval](<Permit.ServerEval.md>),
[Permit.Set](<Permit.Set.md>),
[Permit.Table](<Permit.Table.md>)
