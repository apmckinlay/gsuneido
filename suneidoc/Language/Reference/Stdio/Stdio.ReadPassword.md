<div style="float:right"><span class="builtin">Builtin</span></div>

#### Stdio.ReadPassword

``` suneido
() :string|false
```

Reads a line from standard input (stdin) for the purpose of entering a password or other secret.

The line terminator is **not** included in the returned string.

When standard input is a terminal, the terminal is placed in raw (no echo) mode and each typed character is displayed as `'*'`. Backspace deletes the previous character. Pressing Enter completes the input. Ctrl-C interrupts the process (exits with status 130, the same as a normal Ctrl-C from a shell).

When standard input is **not** a terminal (e.g. redirected from a file or pipe), this behaves the same as [Stdio.Readline](<Stdio.Readline.md>)) - the input is not masked.

Returns `false` when there is no more input (i.e. at end of file).

For example:

``` suneido
Stdio.Write("Password: ")
pw = Stdio.ReadPassword()
```

If an error other than end of file occurs, an exception is thrown.

Stdio is primarily applicable to non-GUI command-line mode. For GUI use e.g. [Print](<../Print.md>) or [ErrorLog](<../ErrorLog.md>).


See also:
[Stdio.Write](<Stdio.Write.md>),
[Stdio.WriteErr](<Stdio.WriteErr.md>),
[Stdio.Readline](<Stdio.Readline.md>)
