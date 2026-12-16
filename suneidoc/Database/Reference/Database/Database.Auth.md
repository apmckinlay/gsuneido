<div style="float:right"><span class="builtin">Builtin</span></div>

### Database.Auth

``` suneido
(@args) => :boolean
```
Clients start up not authorized. Attempted access will throw "not authorized". You can [Use](<../../../Language/Reference/Use.md>) libraries and run code from them.

Calling `Database.Auth` which will call a user defined library `Auth` on the server. This `Auth` function can use Permit to set what is allowed. Arguments passed to `Database.Auth` are passed to `Auth`. For example, you might get a user name and password from the user and pass those so Auth can verify them against a password table.