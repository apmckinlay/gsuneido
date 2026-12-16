// Copyright (C) 2000 Suneido Software Corp. All rights reserved worldwide.
// for global and dynamic variables
function(name)
	{
	Assert(name.GlobalName?())
	try
		Global(name)
	catch (unused, "can't find|error loading")
		return true
	return false
	}
