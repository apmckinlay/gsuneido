// Copyright (C) 2004 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	cl3: UserFuncs
		{
		UserFuncs_lib: #Test_lib
		UserFuncs_n:   3
		}
	cl35: UserFuncs
		{
		UserFuncs_lib: #Test_lib
		UserFuncs_n:   35
		}
	Test_main()
		{
		lib = .MakeLibraryRecord()

		prefix = #UserFuncs_Test

		name = .cl3.NeedFunc(prefix, "123" $ "/**/".Repeat(20))
		Assert(name is: #UserFuncs_Test000001)
		Assert(Global(name) is: 123)

		name = .cl3.NeedFunc(prefix, "456")
		Assert(name is: #UserFuncs_Test000002)
		Assert(Global(name) is: 456)

		name = .cl3.NeedFunc(prefix, "123" $ "/**/".Repeat(20))
		Assert(name is: #UserFuncs_Test000001)
		Assert(Global(name) is: 123)

		name = .cl3.NeedFunc(prefix, "789")
		Assert(name is: #UserFuncs_Test000003)
		Assert(Global(name) is: 789)

		name = .cl3.NeedFunc(prefix, "111")
		Assert(name is: #UserFuncs_Test000004)
		Assert(Global(name) is: 111)

		query = lib $ ' where name > "UserFuncs_Test" and name < "UserFuncs_Test999999"'
		Assert(QueryCount(query) is: 3)
		}

	// This sets up the scenario where a record that has been read already (name1/name2)
	// gets deleted by the next lookup (name3/name4), and is then unavailable when
	// it gets used -
	Test_deletion()
		{
		lib = .MakeLibraryRecord()

		func1 = "function () { return 1 }"
		func2 = "function () { return 2 }"
		func3 = "function () { return 3 }"
		name1 = .cl35.NeedFunc(#UserFuncs_DeleteTest, func1)
		// insterting other records that do not match prefix
		.cl3.NeedFunc(#UserFuncs_BDeleteTest, func1)
		// DON'T Global 'name1' here, that will put it in memory and the code below will
		// not fail corretly
		for i in ..34
			.cl35.NeedFunc(#UserFuncs_DeleteTest,
				"/*this is filler " $ Display(i) $ "*/")

		// insterting other records that do not match prefix
		.cl3.NeedFunc(#UserFuncs_BDeleteTest, func2)

		name2 = .cl35.NeedFunc(#UserFuncs_DeleteTest, func1)
		// record should have been re-output as it was not at the top of the stack
		Assert(name1 isnt: name2)
		name3 = .cl35.NeedFunc(#UserFuncs_DeleteTest, func2)
		name4 = .cl35.NeedFunc(#UserFuncs_DeleteTest, func3)
		Assert(Global(name2)() is: 1)
		Assert(Global(name3)() is: 2)
		Assert(Global(name4)() is: 3)

		Assert(QueryCount(lib $ ' where name =~ "^UserFuncs_DeleteTest"') is: 35)
		}

	Test_max()
		{
		lib = .MakeLibraryRecord()

		func1 = 'function() { return "one" }'
		name = .cl3.NeedFunc(#UserFuncs_MaxTest, func1)
		QueryDo("update " $ lib $ " where name is " $ Display(name) $
			' set name = "UserFuncs_MaxTest999998"')

		name2 = .cl3.NeedFunc(#UserFuncs_BMaxTest, func1)
		Assert(name2 is: #UserFuncs_BMaxTest000001)
		QueryDo("update " $ lib $ " where name is " $ Display(name2) $
			' set name = "UserFuncs_BMaxTest999998"')

		func2 = 'function() { return "two" }'
		name = .cl3.NeedFunc(#UserFuncs_MaxTest, func2)
		Assert(name is: #UserFuncs_MaxTest000001)

		name2 = .cl3.NeedFunc(#UserFuncs_BMaxTest, func2)
		Assert(name2 is: #UserFuncs_BMaxTest000001)

		func3 = 'function() { return "three" }'
		name = .cl3.NeedFunc(#UserFuncs_MaxTest, func3)
		Assert(name is: #UserFuncs_MaxTest000002)

		func4 = 'function() { return "four" }'
		name = .cl3.NeedFunc(#UserFuncs_MaxTest, func4)
		Assert(name is: #UserFuncs_MaxTest000003)

		// orig should be removed
		Assert(QueryEmpty?(lib, name: #UserFuncs_MaxTest999998),
			msg: "999998 not recycled")

		Assert(not QueryEmpty?(lib, name: #UserFuncs_BMaxTest999998),
			msg: "999998 B exists")
		Assert(not QueryEmpty?(lib, name: name2), msg: "uf2 rec should not delete")
		}
	}
