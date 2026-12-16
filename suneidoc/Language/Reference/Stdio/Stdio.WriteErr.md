<div style="float:right"><span class="builtin">Builtin</span></div>

#### Stdio.WriteErr

``` suneido
(s :string) :void
```

Writes a string to standard error (stderr).

The string is written as is, without adding a newline. Use `"\n"` (or `"\r\n"` on Windows) in the string if you want a line break.

For example:

``` suneido
Stdio.WriteErr("something went wrong\n")
```

Stdio is primarily applicable to non-GUI command-line mode. For GUI use e.g. [Print](<../Print.md>) or [ErrorLog](<../ErrorLog.md>).


See also:
[Stdio.Write](<Stdio.Write.md>),
[Stdio.Readline](<Stdio.Readline.md>),
[Stdio.ReadPassword](<Stdio.ReadPassword.md>)
