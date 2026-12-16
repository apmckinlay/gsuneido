// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
class
	{
	CallClass(table)
		{
		permits = GetContributions(#TablePermits)
		if false is options = permits.GetDefault(table, false)
			return #write // default for now
		userRoles = Biz_UserStd.GetCurrentUserRoles()
		for option in options
			if AccessPermissions(option, :userRoles) isnt true // false or readonly
				return #read
		return #write // default for now
		}
	}
