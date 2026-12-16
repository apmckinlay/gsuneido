// Copyright (C) 2010 Suneido Software Corp. All rights reserved worldwide.
class
	{
	CallClass(noData? = false, currency = #USD, skipTags = #(win32, installedSystem),
		dept? = true, additionalServerTests? = false, bookCheckOnly = false,
		largeData? = false, sujs? = false, testType = "")
		{
		result = ""
		DoWithAlertToSuneidoLog()
			{
			result = .doContinuousTests(noData?, currency, skipTags, dept?,
				additionalServerTests?, bookCheckOnly, largeData?, sujs?, testType)
			}
		DeleteFile("TestStart.txt")
		return result
		}

	doContinuousTests(noData?, currency, skipTags, dept?, additionalServerTests?,
		bookCheckOnly = false, largeData? = false, sujs? = false, testType = "")
		{
		result = localtestresult = servertestresult = ""
		try
			{
			Suneido.User = #default
			Suneido.user_roles = #(admin)
			result = ServerEval("ContinuousTests.CreateTablesAndDemoData",
				noData?, currency, dept?, skipTags, largeData?, sujs?)
			.reAuthAfterSetup()
			result $= .getBuiltDateInfo() $ "\r\n"
			result $= "Libraries in use: " $ Libraries().Join(',') $ "\r\n"
			result $= SystemSummary() $ "\r\n"
			libs = Libraries().Difference(skipTags)
			result $= Opt("Skipped Libraries for System Tests: ",
				Libraries().Intersect(skipTags).Join(','), "\r\n")
			if result.Has?(#ERROR)
				return result $ "\nERROR: ContinuousTests.CreateTablesAndDemoData " $
					"failed, continuous test ABORTED\n"
			if bookCheckOnly
				return result
			if largeData?
				Suneido.ValidateQueryAny1? = true
			localtestresult = TestRunner.Run(
				TestObserverStringLog(Opt(testType, '_') $ "systems_test_log.txt",
					quiet:), :libs)
			result $= localtestresult
			if additionalServerTests?
				{
				servertestresult = "Server Ran Tests\r\n" $
					TestRunner.RunOnServer(:libs,
						logFile: Opt(testType, '_') $ "server_systems_test_log.txt")
				result $= servertestresult
				}
			result $= .RunNightlyChecks(skipTags)

			if not Sys.Client?()
				{
				count = QueryCount(#views)
				result $= "Check Views (" $ count $ ')'
				if "" is s = CheckViews()
					result $= " - OKAY\n"
				else
					result $= " - FAILURES:\n" $ s $ '\n'
				}
			}
		catch (x)
			result $= "FAILURES: " $ x $ '\n' $ FormatCallStack(x.Callstack()) $ '\n'
		.processTestResults(testType, localtestresult, servertestresult)
		return result
		}

	reAuthAfterSetup()
		{
		// need to reauth after demodata
		if NewAuth?() and (Sys.Client?() or Sys.Standalone?())
			if not Database.Auth(#default, #default)
				throw "authentication failed after demo data setup"
		}

	getBuiltDateInfo()
		{
		if Sys.Client?()
			return "Server Build date: " $ ServerEval("Built") $ "\r\n" $
				"Client Build date: " $ Built()
		else
			return "Build date: " $ Built()
		}

	CreateTablesAndDemoData(noData?, currency, dept?, skipTags = #(), largeData? = false,
		sujs? = false)
		{
		result = ""
		Plugins().ForeachContribution(#ContinuousTests, #demoData, showErrors:)
			{|x|
			result $=
				(x.createDemoData)(noData?, currency, dept?, skipTags, largeData?, :sujs?)
			}
		// ensure the data is all written to disk, so the query optimization will work properly
		Database.Check()
		return result
		}

	RunNightlyChecks(skipTags = #())
		{
		result = ""
		Plugins().ForeachContribution(#ContinuousTests, #nightlyChecks, showErrors:)
			{|x|
			result $= (x.nightlyCheck)(:skipTags)
			}
		return result
		}

	processTestResults(testtype, localtestresult, servertestresult)
		{
		Plugins().ForeachContribution(#ContinuousTests, #testResults, showErrors:)
			{|x|
			(x.procesTestResults)(testtype, localtestresult, servertestresult)
			}
		}
	}
