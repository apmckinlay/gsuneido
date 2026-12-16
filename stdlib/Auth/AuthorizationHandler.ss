// Copyright (C) 2017 Suneido Software Corp. All rights reserved worldwide.
// Handles authorizing with token on command line or default to Login
// Also provides AddTokenToCmdLine
class
	{
	CallClass(cmdline)
		{
		// always remove token from command line, whether needed or not
		file = cmdline.Extract(pat = `^t@(\S+)`) // t@<filename>
		token = file isnt false
			? .getFile(file)
			: cmdline.Extract(pat = `^t:(\S+)`) // t:<token>
		if token isnt false
			cmdline = cmdline.Replace(pat).Trim()
		.runIfInstaller(cmdline)
		if .authorized?(token)
			{
			if token isnt false and NewAuth?()
				.alert("unnecessary command line authorization")
			return cmdline
			}
		if token is false
			return cmdline.Has?("_UpdateClientCopies") and cmdline.Has?(#shortcutName)
				? cmdline
				: "Login(origCmd:" $ Display(cmdline) $ ')'
		Suneido.defaultLoginReason = "token supplied"
		if .authorize(.decode(token))
			return cmdline
		.fatal("command line authorization failed")
		}

	getFile(file)
		{
		return (false is s = GetFile(file)) ? "" : s
		}

	// for test
	runIfInstaller(cmdline)
		{
		return Auth.RunIfInstaller(.decode(cmdline)) // installer will exit from here
		}

	authorized?(token)
		{
		try
			Database.Check()
		catch (unused, "not authorized")
			return NewAuth?() and token is false
				? Database.Auth(#default, "")
				: false
		return true
		}

	decode(token)
		{
		try
			return Base64.Decode(token)
		catch
			return ""
		}

	authorize(token) // overridden by test
		{
		return Database.Auth(token)
		}

	alert(msg) // overridden by test
		{
		Alert(msg)
		}

	fatal(msg) // overridden by test
		{
		Fatal(msg)
		}

	AddTokenToCmdLine(cmd)
		{
		return " t:" $ Base64.Encode(.token()) $ Opt(' ', cmd.Trim())
		}

	token() // overridden by test
		{
		return NewAuth?() ? Auth.Token() : Database.Token()
		}
	}
