// Copyright (C) 2017 Suneido Software Corp. All rights reserved worldwide.
KeyControl
	{
	CustomizableOptions: (mandatory, hidden, readonly, tabover)
	FieldControl: #CustomKeyField
	New(@args) // expecting customField
		{
		super(@.setupInstance(args))
		}

	setupInstance(args)
		{
		args = .Setup_CustomKeyControl(args)
		if .unauthorized? = .queryUnauthorized?(args.query)
			args.query = #unauthorized // Non-existent table to handle: QueryColumns
		return args
		}

	queryUnauthorized?(query)
		{
		return not .Member?(#unauthorized?)
			? not TableAuthorized?(query)
			: .unauthorized?
		}

	Setup_CustomKeyControl(args)
		{
		args = args.Copy()
		field = args.customField
		args.field = #name
		args.query = field $ "_table"
		args.columns = #(name, desc)
		args.access = "Access_" $ field
		args.customizeQueryCols = true
		return args
		}

	On_DropDown()
		{
		if .unauthorized?
			.alertUser()
		else
			super.On_DropDown()
		}

	alertUser()
		{
		.AlertWarn("Custom Field Unauthorized",
			"Custom field is unauthorized in this session.\r\n" $
				"Please sign out and sign back in to use it.")
		}

	KeyIdField_Access()
		{
		if .unauthorized?
			.alertUser()
		else
			super.KeyIdField_Access()
		}

	QueryUnauthorized?()
		{
		return .unauthorized?
		}

	GetReadOnly()
		{
		return .unauthorized? ? false : super.GetReadOnly()
		}

	ValidData?(@args)
		{
		field = args.customField
		args = args.Copy()
		args.query = field $ "_table"
		args.field = #name
		return .queryUnauthorized?(args.query)
			? false
			: super.ValidData?(@args)
		}
	}
