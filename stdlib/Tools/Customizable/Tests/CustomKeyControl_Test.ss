// Copyright (C) 2017 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Setup()
		{
		// Can't use .MakeTable because we need the table name to end with _table
		.custFieldName = .TempName()
		.custTableName = .custFieldName $ "_table"
		Database("ensure " $ .custTableName $ " (name, desc) key(name)")
		QueryOutput(.custTableName,
			[name: "My Custom Field",
				desc: "My Custom Field"])
		}

	Test_ValidData()
		{
		args = ["My Custom Field", allowOther: false, mandatory: false,
			customField: .custFieldName]

		Assert(CustomKeyControl.ValidData?(@args))

		args = ["My Invalid Field", allowOther: false, mandatory: false,
			customField: .custFieldName]
		Assert(CustomKeyControl.ValidData?(@args) is: false)
		}

	Test_setup_on_class()
		{
		args = [#CustomKey, customField: .custFieldName]
		setup = CustomKeyControl.Setup_CustomKeyControl(args)
		Assert(setup.query is: .custTableName)
		Assert(setup.field is: #name)
		Assert(setup.access is: "Access_" $ .custFieldName)
		Assert(not args.Member?(#query))
		}

	Test_setupInstance()
		{
		args = [customField: #custom_123]
		access = Mock(CustomKeyControl)
		access.When.setupInstance([anyArgs:]).CallThrough()
		access.When.queryUnauthorized?(#custom_123_table).Return(false, true)
		setup = access.setupInstance(args)
		Assert(setup.query is: #custom_123_table)
		Assert(setup.access is: #Access_custom_123)
		args.customField = #custom_456
		setup = access.setupInstance(args)
		Assert(setup.query is: #unauthorized)
		}

	Teardown()
		{
		Database("destroy " $ .custTableName)
		super.Teardown()
		}
	}
