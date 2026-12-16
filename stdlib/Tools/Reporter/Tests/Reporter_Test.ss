// Copyright (C) 2005 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Setup()
		{
		.TearDownIfTablesNotExist(#params)
		super.Setup()
		}

	Test_save()
		{
		// testing if HandleReportMenu failed
		mock = .mockSave(data = [report: #reporter_test_report_design])
		rpt_rec = [report: #reporter_test_report, params: data]
		mock.When.Reporter_handleReportMenu(rpt_rec).Return(false)
		mock.Eval(Reporter.Reporter_save)
		mock.Verify.Never().Reporter_output_params(rpt_rec)
		mock.Verify.Never().Dirty?([anyArgs:])

		// testing if output_params failed
		mock = .mockSave(data = [report: #reporter_test_report_design])
		rpt_rec = [report: #reporter_test_report, params: data]
		mock.When.Reporter_handleReportMenu(rpt_rec).Return(true)
		mock.When.Reporter_output_params(rpt_rec).Throw(#interrupt)
		Assert({ mock.Eval(Reporter.Reporter_save) } throws: #interrupt)
		mock.Verify.Reporter_output_params(rpt_rec)
		mock.Verify.Never().Dirty?([anyArgs:])

		// testing if everything is ok
		mock = .mockSave(data = [report: #reporter_test_report_design])
		rpt_rec = [report: #reporter_test_report, params: data]
		mock.When.Reporter_handleReportMenu(rpt_rec).Return(true)
		mock.When.Reporter_output_params(rpt_rec).Return(true)
		mock.Eval(Reporter.Reporter_save)
		mock.Verify.Never().Reporter_saveWarningMessage()
		mock.Verify.Reporter_output_params(rpt_rec)
		mock.Verify.Dirty?(false)
		}

	mockSave(data)
		{
		mock = Mock(Reporter)
		mock.When.Reporter_prepare_to_save().Return(data)
		mock.When.Dirty?([anyArgs:]).Return(false)
		mock.When.Reporter_isScheduledReport?([anyArgs:]).Return(false)
		mock.When.CheckScheduled([anyArgs:]).CallThrough()
		mock.Reporter_rpt = Mock()
		mock.Reporter_rpt.When.GetSaveName().Return(#reporter_test_report)
		mock.Reporter_source = #reporter_test_source
		return mock
		}

	Test_save_scheduled()
		{
		mock = Mock(Reporter)
		data = [report: #reporter_test_report_design]
		mock.When.Reporter_prepare_to_save().Return(data)
		mock.When.Dirty?([anyArgs:]).Return(false)
		mock.When.Reporter_isScheduledReport?([anyArgs:]).Return(true)
		mock.When.CheckScheduled([anyArgs:]).CallThrough()
		mock.When.Reporter_saveWarningMessage().Return(false, true)
		mock.Reporter_rpt = Mock()
		mock.Reporter_rpt.When.GetSaveName().Return("Reporter - reporter_test_report")
		mock.Reporter_source = #reporter_test_source
		rpt_rec = [report: "Reporter - reporter_test_report", params: data]
		mock.When.Reporter_handleReportMenu(rpt_rec).Return(true)
		mock.When.Reporter_output_params(rpt_rec).Return(true)

		// user picked cancel
		mock.Eval(Reporter.Reporter_save)
		mock.Verify.Reporter_saveWarningMessage()
		mock.Verify.Never().Reporter_output_params(rpt_rec)
		mock.Verify.Never().Dirty?([anyArgs:])

		// user picked ok
		mock.Eval(Reporter.Reporter_save)
		mock.Verify.Times(2).Reporter_saveWarningMessage()
		mock.Verify.Reporter_output_params(rpt_rec)
		mock.Verify.Dirty?(false)
		}

	Test_validFormula_validateFormulaName()
		{
		mock = Mock(Reporter)
		mock.When.validFormula([anyArgs:]).CallThrough()
		mock.When.validateFormulaName([anyArgs:]).CallThrough()

		prompt = #TestFormula
		formula = Object(calc: prompt, formula: #notTesting, form_val:, type: "")

		results = mock.validFormula(formula, prompt, [], [], [])
		Assert(results is: `Format is required for formula: TestFormula`)

		formula.type = #Dollar
		results = mock.validFormula(formula, prompt, [], [], [])
		Assert(results is: `Should not have both Formula and Menu Option`)

		results = mock.validFormula(formula, prompt, [prompt], [], [])
		Assert(results
			is: `Formula field name TestFormula is a duplicate. ` $
				`Please rename one of the formulas.`)

		results = mock.validFormula(formula, prompt, [], [prompt], [])
		Assert(results
			is: `Formula field name TestFormula is in use. Please rename the formula.`)

		formula.form_val = false
		formula.calc = prompt = ""
		results = mock.validFormula(formula, prompt, [], [], [])
		Assert(results is: ``)

		formula.calc = prompt = #TestFormula
		results = mock.validFormula(formula, prompt, [], [], [])
		Assert(results is: ``)
		}

	Test_validateFormulaCodeEmpty()
		{
		// An empty client batch succeeds without requiring report/select-field state.
		Assert(Reporter.Reporter_validateFormulaCode(#()) is: "")
		// An empty server batch has no error and no definitions to unload.
		Assert(Reporter.ValidateFormulaCode(SelectFields().Serialize(), #())
			is: #(msg: "", unload: ()))
		}

	Test_ValidateFormulaCodeServerBatch()
		{
		mock = .mockFormulaValidation()
		_newFn = [formulaCode: "function () { return 7 }", ddName: #Field_calc0]
		_extraCheck = ""
		sf = SelectFields()
		sf.AddField(#calc0, "Test Formula")
		sf.AddField(#calc1, "Second Formula")
		formula = .validationFormula()
		formulas = [Object(:formula, prompt: "Test Formula"),
			Object(:formula, prompt: "Second Formula")]
		response = mock.Eval(Reporter.ValidateFormulaCode, sf.Serialize(), formulas)
		// Valid formulas return no error and deduplicate the stubbed DD unload name.
		Assert(response is: #(msg: "", unload: (Field_calc0)))
		// Construct the first formula using its resolved field and selected type.
		mock.Verify.constructFormula([any:], "Test Formula",
			"Number, no decimals", "2 + 5", #calc0)
		// The same batch also constructs the second formula with its own field.
		mock.Verify.constructFormula([any:], "Second Formula",
			"Number, no decimals", "2 + 5", #calc1)
		// Successful validation preserves generated DDs.
		mock.Verify.Never().DeleteDD([anyArgs:])
		}

	Test_ValidateFormulaCodeServerFieldName()
		{
		sf = SelectFields()
		sf.AddField(#standard_field, "Test Formula")
		response = Reporter.ValidateFormulaCode(sf.Serialize(),
			#((formula: (), prompt: "Test Formula")))
		// Reject standard field names before construction, with nothing to unload.
		Assert(response
			is: #(unload: (),
				msg: "Formula field name Test Formula is in use. Please rename the " $
					"formula."))
		}

	Test_ValidateFormulaCodeServerValidation()
		{
		mock = .mockFormulaValidation()
		_extraCheck = ""
		sf = SelectFields()
		sf.AddField(#calc0, "Test Formula")
		formula = .validationFormula()
		mock.When.DeleteDD([anyArgs:]).Do({ })
		for code in #(false, "")
			{
			_newFn = [formulaCode: code, ddName: #Field_calc0]
			response = mock.Eval(Reporter.Reporter_checkFormulaCode, sf,
				formula, "Test Formula")
			// Failed translation or missing code reports an error and unloads the DD.
			Assert(response
				is: #(unload: (Field_calc0),
					msg: "Invalid or missing operators in formula Test Formula."))
			}
		_newFn = [formulaCode: [err: "translation error"], ddName: #Field_calc0]
		response = mock.Eval(Reporter.Reporter_checkFormulaCode, sf,
			formula, "Test Formula")
		// Preserve the translator's error and include the failed DD for unloading.
		Assert(response is: #(msg: "translation error", unload: (Field_calc0)))
		_newFn = [formulaCode: "function () { return 7 }", ddName: #Field_calc0]
		_extraCheck = "extra check error"
		response = mock.Eval(Reporter.Reporter_checkFormulaCode, sf,
			formula, "Test Formula")
		// Extra-check failures also return their message and the DD unload name.
		Assert(response is: #(msg: "extra check error", unload: (Field_calc0)))
		// Each of the four invalid cases deletes its generated DD.
		mock.Verify.Times(4).DeleteDD(#Field_calc0)
		_newFn = [formulaCode: "", ddName: #Field_calc0]
		_extraCheck = ""
		formula.form_val = true
		response = mock.Eval(Reporter.Reporter_checkFormulaCode, sf,
			formula, "Test Formula")
		// Menu-option values allow empty code but still require client DD unloading.
		Assert(response is: #(msg: "", unload: (Field_calc0)))
		// The valid menu-option case does not cause an additional DD deletion.
		mock.Verify.Times(4).DeleteDD(#Field_calc0)
		}

	// Stops at the first error and returns unload names only for checked formulas.
	Test_ValidateFormulaCodeBatch()
		{
		mock = Mock(Reporter)
		mock.When.
			checkFormulaCode([anyArgs:]).
			Return(
				[msg: "", unload: #(Field_calc0)],
				[msg: "first error", unload: #(Field_calc1)],
				[msg: "second error", unload: #(Field_calc2)],
				[msg: "", unload: #(Field_calc3)])
		formulas = Object()
		for i in ..4
			formulas.Add(Object(formula: i, prompt: "Formula " $ i))
		response = mock.Eval(Reporter.ValidateFormulaCode,
			SelectFields().Serialize(), formulas)
		// Return the first error and unload names through the failing formula.
		Assert(response
			is: #(msg: "first error",
				unload: (Field_calc0, Field_calc1)))
		// Later formulas are not checked after the second formula fails.
		mock.Verify.Times(2).checkFormulaCode([anyArgs:])
		}

	// Collects applicable rows into one batch and propagates validation errors.
	Test_collectFormulaValidationBatch()
		{
		mock = Mock(Reporter)
		mock.Reporter_rpt = Mock()
		mock.Reporter_rpt.When.GetSelectFields().Return(SelectFields())
		mock.Data = Mock()
		first = .validationFormula()
		second = .validationFormula().Copy()
		second.calc = " Second Formula "
		menu = .validationFormula().Copy()
		menu.calc = "Menu Formula"
		menu.formula = ""
		menu.form_val = true
		mock.Data.When.
			Get().
			Return([formulas: [first, second, menu,
						[calc: "", formula: '2', form_val: false],
						[calc: #Unused, formula: "", form_val: false]]])
		mock.When.validFormula([anyArgs:]).Return("")
		mock.When.validateFormulaCode([anyArgs:]).Return("")
		mock.When.validateFormulaValues([anyArgs:]).Return("")
		// Successful local and batch checks report no validation error.
		Assert(mock.Eval(Reporter.Reporter_validate_formula_menu_options) is: "")
		batch = [Object(formula: first, prompt: "Test Formula"),
			Object(formula: second, prompt: "Second Formula"),
			Object(formula: menu, prompt: "Menu Formula")]
		// One batch includes active rows with trimmed prompts, excluding unused rows.
		mock.Verify.validateFormulaCode(batch)
		mock.When.validateFormulaCode([anyArgs:]).Return("batch error")
		// A server validation error is returned unchanged to the caller.
		Assert(mock.Eval(Reporter.Reporter_validate_formula_menu_options)
			is: "batch error")
		// Value checks ran only on success, not after the batch error.
		mock.Verify.validateFormulaValues([anyArgs:])
		}

	validationFormula()
		{
		return [calc: "Test Formula", type: "Number, no decimals",
			formula: "2 + 5", form_val: false]
		}

	mockFormulaValidation()
		{
		mock = Mock(Reporter)
		mock.When.checkFormulaCode([anyArgs:]).CallThrough()
		mock.When.constructFormula([anyArgs:]).Return({ _newFn })
		mock.When.extraFormulaCheck([anyArgs:]).Return({ _extraCheck })
		return mock
		}

	Test_buildHistoryString()
		{
		buildHisStr = Reporter.Reporter_buildHistoryString
		Assert(buildHisStr(#created, []) is: "")
		// stored users prior to this, will never not have user so no history without it
		data = [created_on: #20220408]
		Assert(buildHisStr(#created, data) is: "")
		// lots of reports with only users creating them, so at least show that info
		data = [created_by: "Joe ReportMaker"]
		Assert(buildHisStr(#created, data)
			is: "Created by Joe ReportMaker\r\n")

		data.created_on = #20220408
		data.last_modified_on = #20220607
		data.last_modified_by = #Blake
		Assert(buildHisStr(#created, data)
			is: "Created on " $ #20220408.ShortDate() $ " by Joe ReportMaker\r\n")
		Assert(buildHisStr(#last_modified, data)
			is: "Last Modified on " $ #20220607.ShortDate() $ " by Blake\r\n")

		data = [created_by: #Blake]
		allStringOldData = buildHisStr("created", data) $
			buildHisStr("last_modified", data) $ buildHisStr("last_ran", data)
		Assert(allStringOldData is: "Created by Blake\r\n")

		data = [created_by: #Blake, last_ran_on: #20220601, last_ran_by: "Someone else"]
		allStringPartialData = buildHisStr("created", data) $
			buildHisStr("last_modified", data) $ buildHisStr("last_ran", data)
		Assert(allStringPartialData
			is: "Created by Blake\r\nLast Ran on " $ #20220601.ShortDate() $
				" by Someone else\r\n")
		}

	Test_save?()
		{
		mock = Mock(Reporter)
		// Methods being suppressed
		mock.When.AlertInfo([anyArgs:]).Do({ })
		mock.When.SetSaveName([anyArgs:]).Do({ })
		mock.When.On_Save_As([anyArgs:]).Return(false)
		mock.When.stdReportPrefix([anyArgs:]).Return(false)
		// Return values to be manipulated:
		mock.When.OverwriteReport?([anyArgs:]).Return(ID.NO)
		// Methods being tested:
		mock.When.save?([anyArgs:]).CallThrough()
		mock.When.CheckName([anyArgs:]).CallThrough()
		mock.When.saveStandardReport([anyArgs:]).CallThrough()

		// Name is '', On_Save_As is called
		Assert(.testSave(mock, "", "") is: false)
		mock.Verify.On_Save_As()
		mock.Verify.Never().CheckName([anyArgs:])
		mock.Verify.Never().saveStandardReport([anyArgs:])

		// Name is false, CheckName is called and immediately returns
		Assert(.testSave(mock, false, "") is: false)
		mock.Verify.CheckName(false, "")
		mock.Verify.Never().AlertInfo([anyArgs:])
		mock.Verify.Never().saveStandardReport([anyArgs:])

		// Name contains non alpha-numeric characters, user is informed
		name = "My^Report1"
		stdReportPrefix = #TestPrefix
		Assert(.testSave(mock, name, stdReportPrefix) is: false)
		mock.Verify.AlertInfo("Save As",
			"You can only use alpha-numeric characters (letters and numbers) " $
				"and spaces in the name.\n\nPlease save as a different name.")
		mock.Verify.Never().saveStandardReport([anyArgs:])

		// Name is prefixed by the system standard prefix, user is informed
		name = "TestPrefix My Report1"
		Assert(.testSave(mock, name, stdReportPrefix) is: false)
		mock.Verify.AlertInfo("Save As",
			"Reporter name cannot start with 'TestPrefix'.\n\n" $
				"Please save as a different name.")
		mock.Verify.Never().saveStandardReport([anyArgs:])
		// Prefix is false, previous validation is bypassed
		Assert(.testSave(mock, name, false))
		mock.Verify.saveStandardReport([anyArgs:])

		// save_name is a "standard" report, and a non-standard variant exists
		// User chooses to rename the report via On_Save_As()
		name = "My Report1"
		Assert(.testSave(mock, name, stdReportPrefix) is: false)
		mock.Verify.AlertInfo("Save As",
			'Standard TestPrefix reports cannot be modified.\n\nSaving as "' $ name $ '"')
		// Prefix is false, previous validation is bypassed
		Assert(.testSave(mock, name, false))
		mock.Verify.SetSaveName(name)
		mock.Verify.SetSaveName('~' $ stdReportPrefix $ ' ' $ name)
		mock.Verify.Times(2).On_Save_As()

		// save_name is a "standard" report, and a non-standard variant exists
		// User chooses to overwrite a pre-existing non-standard variant
		name = "My Report2"
		mock.When.OverwriteReport?([anyArgs:]).Return(ID.YES)
		Assert(.testSave(mock, name, stdReportPrefix))
		mock.Verify.AlertInfo("Save As",
			'Standard TestPrefix reports cannot be modified.\n\nSaving as "' $ name $ '"')
		// Prefix is false, previous validation is bypassed
		Assert(.testSave(mock, name, false))
		mock.Verify.SetSaveName(name)
		mock.Verify.Never().SetSaveName('~' $ stdReportPrefix $ ' ' $ name)
		mock.Verify.Times(2).On_Save_As()

		// save_name is a "standard" report, and a non-standard variant exists
		// User chooses to cancel the process
		name = "My Report3"
		mock.When.OverwriteReport?([anyArgs:]).Return(ID.CANCEL)
		Assert(.testSave(mock, name, stdReportPrefix) is: false)
		mock.Verify.AlertInfo("Save As",
			'Standard TestPrefix reports cannot be modified.\n\nSaving as "' $ name $ '"')
		// Prefix is false, as such, most of the checking is bypassed / unnecessary
		Assert(.testSave(mock, name, false))
		mock.Verify.SetSaveName(name)
		mock.Verify.SetSaveName('~' $ stdReportPrefix $ ' ' $ name)
		mock.Verify.Times(2).On_Save_As()
		}

	testSave(mock, name, prefix)
		{
		return mock.save?(name, "Reporter - ~" $ prefix $ ' ' $ name, prefix)
		}
	}
