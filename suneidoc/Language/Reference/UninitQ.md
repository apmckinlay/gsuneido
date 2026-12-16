<div style="float:right"><span class="builtin">Builtin</span></div>

### Uninit?

``` suneido
(name :string) :boolean
```

Takes a global (capitalized) name and returns whether it is defined.
Throws an exception if the name is not a valid global name.

For example:

```
Uninit?("Uninit?")
=> true
```