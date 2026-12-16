// Copyright (C) 2018 Suneido Software Corp. All rights reserved worldwide.
function()
	{
	if false is failed = GetFile("failedTests.txt")
		return

	dir = Dir("*.*")
	if false is index = dir.FindIf({ it is "stillRunningResults.txt" })
		{
		path = ExeDir()
		testName = false is path.Has?(#standalone)
			? #Standalone
			: "Client/Server"
		ContinuousTest_Base.SendResults("Continuous Tests - " $ testName $ " Failure",
			"Expected a stillRunningResults.txt file but none was found.  " $
				"All tests failed to complete")
		return
		}

	split = "\r\n===============================================================\r\n"
	msg = split
	for test in failed.Lines()
		msg $= "ERROR: Following test crashed after starting: " $ test $ "\r\n"
	if false isnt loaddblog = GetFile("loaddblog.txt")
		{
		if loaddblog.Has?(#FATAL)
			msg $= split $ loaddblog $ split
		DeleteFile("loaddblog.txt")
		}
	AddFile(dir[index], msg)
	DeleteFile("failedTests.txt")
	}
