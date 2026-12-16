// Copyright (C) 2012 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Test_FormulasWhichExtend()
		{
		w = Reporter_make_extend.Reporter_make_extend_which_extend

		deps = #(none: (), before: (x), after: (count),
			indirect_before: (before), indirect_after: (after),
			before2: (x, force_before), force_before: (id),
			after2: (total_amount, force_after), force_after: (desc))
		b = #(id, desc, x, y, amount)
		sf = #(count, total_amount)
		sb = #(id, desc)
		which = w(deps, b, sb, sf)
		Assert(which
			is: #(before: 0, after: 1,
				indirect_before: 0, indirect_after: 1,
				before2: 0, force_before: 0, after2: 1, force_after: 1,
				desc: 0, id: 0))

		b = #(date, amount)
		sb = #(month)
		sf = #(count, total_amount, total_days)
		deps = #(month: (), days: ())
		which = w(deps, b, sb, sf)
		Assert(which is: #(month: 0, days: 0))
		}

	Test_compilable?()
		{
		buildFn = Reporter_make_extend.Reporter_make_extend_buildFormulaFunction
		compilable? = Reporter_make_extend.Reporter_make_extend_compilable?

		fn = buildFn(#(a, b), "a + b", "Test Formula")
		Assert(compilable?(fn))

		fn = buildFn(#(), "2 + 5", "Test Formula")
		Assert(compilable?(fn))

		fn = buildFn(#(a, b), "a + ", "Test Formula")
		Assert(compilable?(fn) is: false)

		fn = buildFn(#(), #if, "Test Formula")
		Assert(compilable?(fn) is: false)
		}

	Test_buildFormulaFunction()
		{
		buildFn = Reporter_make_extend.Reporter_make_extend_buildFormulaFunction
		fn = buildFn(#(a, b), "a + b", "Test Formula")
		Assert(Suneido.Compile(fn)(1, 2) is: 3)

		fn = buildFn(#(), #Max, "Test Formula")
		Suneido.Compile(fn)() // should not throw error
		}

	Test_constructFormulasCheckOnly()
		{
		sf = SelectFields()
		sf.AddField(#calc0, "Test Formula")
		construct = Reporter_make_extend.Reporter_make_extend_constructFormulas
		formulas = [.formula("2 + 5"), .formula("Max(2, 5)")]
		Assert(construct(sf, formulas, checkOnly:)
			is: #((name: NameForCheck, fields: ()), (name: NameForCheck, fields: ())))
		Assert({ construct(sf, [.formula("2 +")], checkOnly:) }
			throws: "Reporter: Invalid Formula for Test Formula")
		badField = .formula('2')
		badField.field = #other
		Assert({ construct(sf, [badField], checkOnly:) }
			throws: "Reporter: Invalid formula field name")
		}

	Test_constructFormulasHttpError()
		{
		_reporterFormulaResponse =
			"ConfiglibHttp: SocketClient: dial tcp: " $ "lookup OCL-SVR2022: i/o timeout"
		reporter = Reporter_make_extend
			{
			Reporter_make_extend_runConstructFormulas(@unused)
				{
				return throw _reporterFormulaResponse
				}
			}
		construct = reporter.Reporter_make_extend_constructFormulas
		sf = SelectFields()
		formulas = [.formula("2 + 5")]
		Assert({ construct(sf, formulas, false) }
			throws: "Reporter: The connection to the server timed out while preparing " $
				"the report. Please try running the report again.")

		_reporterFormulaResponse = "ConfiglibHttp: SocketClient: connection refused"
		Assert({ construct(sf, formulas, false) } throws: _reporterFormulaResponse)
		}

	formula(formula, field = #calc0)
		{
		return Object(prompt: "Test Formula", type: "Number, no decimals",
			:formula, :field)
		}

	batchClass: Reporter_make_extend
		{
		Reporter_make_extend_makeFormula(sf, prompt, type, formula, field,
			checkOnly/*unused*/)
			{
			_batchCalls.Add(field)
			result = Reporter_make_extend.Reporter_make_extend_makeFormula(sf, prompt,
				type, formula, field, checkOnly:)
			result.name = "Reporter_" $ field
			return result
			}
		}

	Test_constructFormulasBatch()
		{
		_batchCalls = Object()
		sf = SelectFields()
		sf.AddField(#calc0, "Test Formula")
		formulas = [.formula("Max(2, 5)"), .formula("Max(3, 7)", #calc1)]
		response = .batchClass.ConstructFormulas(sf.Serialize(), formulas)
		Assert(response.results
			is: #((name: Reporter_calc0, fields: ()), (name: Reporter_calc1, fields: ())))
		Assert(response.unload
			is: #(Field_calc0, Reporter_calc0, Field_calc1, Reporter_calc1))
		Assert(_batchCalls is: #(calc0, calc1))
		}

	Test_constructFormulasPartialFailure()
		{
		_batchCalls = Object()
		sf = SelectFields()
		sf.AddField(#calc0, "Test Formula")
		formulas = [.formula("Max(2, 5)"), .formula("2 +", #calc1),
			.formula("Max(3, 7)", #calc2)]
		response = .batchClass.ConstructFormulas(sf.Serialize(), formulas)
		Assert(response.reporterError is: "Reporter: Invalid Formula for Test Formula")
		Assert(response.results is: #((name: Reporter_calc0, fields: ())))
		Assert(response.unload is: #(Field_calc0, Reporter_calc0, Field_calc1))
		Assert(_batchCalls is: #(calc0, calc1))
		}

	Test_constructFormulasEmpty()
		{
		construct = Reporter_make_extend.Reporter_make_extend_constructFormulas
		Assert(construct(SelectFields(), #(), true) is: #())
		}

	Test_callClassCheckOnly()
		{
		_serializations = Object()
		sf = new SelectFields
			{
			Serialize() { _serializations.Add(true); return super.Serialize() }
			}()
		sf.AddField(#calc0, "First Formula")
		sf.AddField(#calc1, "Second Formula")
		foreach = {|block|
			block(0, "First Formula", "2 + 5", row: [type: "Number, no decimals"])
			block(1, "Second Formula", "First Formula + 1",
				row: [type: "Number, no decimals"])
			}
		extends = Reporter_make_extend([reporter_summarizeby_cols: ""], sf, foreach,
			fields = Object(), where = Object(), #(), #(), checkOnly:)
		Assert(extends[1]
			is: "extend calc0 = NameForCheck()\n" $
				"extend calc1 = NameForCheck(calc0)\n")
		Assert(fields is: #(calc0))
		Assert(where is: #(calc0, calc1))
		Assert(_serializations.Size() is: 1)
		}
	}
