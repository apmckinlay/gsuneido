<div style="float:right"><span class="builtin">Builtin</span></div>

#### Stdio.Readline

``` suneido
() :string|false
```

Reads the next line from standard input (stdin).

The line terminator is **not** included in the returned string. Trailing carriage returns ('\r') are also removed, so lines with Windows style "\r\n" endings are returned the same as Unix style "\n" endings.

If there is a final line without a terminating newline, it is returned normally. Returns `false` when there is no more input (i.e. at end of file).

For example:

``` suneido
while false isnt line = Stdio.Readline()
    Stdio.Write("got: " $ line $ "\n")
```

If an error other than end of file occurs, an exception is thrown.

Stdio is primarily applicable to non-GUI command-line mode. For GUI use e.g. [Print](<../Print.md>) or [ErrorLog](<../ErrorLog.md>).


See also:
[Stdio.Write](<Stdio.Write.md>),
[Stdio.WriteErr](<Stdio.WriteErr.md>),
[Stdio.ReadPassword](<Stdio.ReadPassword.md>)
