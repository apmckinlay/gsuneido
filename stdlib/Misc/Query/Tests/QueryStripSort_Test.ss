// Copyright (C) 2006 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Test_main()
		{
		Assert(Query.StripSort(#tables) is: #tables)
		Assert(Query.StripSort("tables sort totalsize") is: #tables)
		Assert(Query.StripSort("tables where table is 123 sort totalsize")
			is: "tables where table is 123")
		Assert(Query.StripSort("tables extend sort_field = 1")
			is: "tables extend sort_field = 1")
		Assert(Query.StripSort(
				"/* tableHint: tables */ tables join by(table) columns sort column")
			is: "/* tableHint: tables */ tables join by(table) columns")
		Assert(Query.StripSort("/*CHECKQUERY SUPPRESS: PROJECT NOT UNIQUE*/tables " $
				"join by (table) columns /*CHECKQUERY SUPPRESS: JOIN MANY TO MANY*/ " $
				"sort column")
			is: "/*CHECKQUERY SUPPRESS: PROJECT NOT UNIQUE*/" $
				"tables join by (table) columns " $
				"/*CHECKQUERY SUPPRESS: JOIN MANY TO MANY*/")
		}
	}
