// Copyright (C) 2009 Suneido Software Corp. All rights reserved worldwide.
class
	{
	CallClass(field, prompt, customLib)
		{
		table = field $ "_table"
		Database("ensure " $ table $ " (name, desc) key(name)")

		ConfiglibHttp.Run(#CreateAccess, customLib, field, prompt)
		return Object(control: Object(customField: field))
		}

	UpdateProperties(field, prompt, customLib)
		{
		ConfiglibHttp.Run(#UpdateAccess, customLib, field, prompt)
		access_field = "Access_" $ field
		LibUnload(access_field)
		ServerEval(#LibUnload, access_field)
		return Object(control: Object(customField: field))
		}

	CreateAccess(lib, field, prompt)
		{
		if lib isnt #configlib
			SuneidoLog("WARNING: CustomTable create Access in " $ lib, calls:)

		Transaction(update:)
			{|t|
			maxNum = t.QueryMax(lib, #num, 0)
			t.QueryOutput(lib,
				[name: "Access_" $ field,
					text: "#(Browse, " $ field $ "_table, title: " $ Display(prompt) $
						')',
					num: maxNum + 1,
					group: -1, parent: 0])
			}
		return true
		}

	UpdateAccess(lib, field, prompt)
		{
		text = "#(Browse, " $ field $ "_table, title: " $ Display(prompt) $ ')'
		QueryDo("update " $ lib $ " where name = " $ Display("Access_" $ field) $
			" set text = " $ Display(text))
		return true
		}
	}
