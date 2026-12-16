// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
Controller
	{
	CallClass(hwnd, before, after, lib = "", recname = "")
		{
		return Dialog(hwnd, [this, before, after, :lib, :recname],
			keep_size: #AiAgentDiff, closeButton?:,
			title: "Approve Changes" $ Opt(" - ", lib, ':' $ recname))
		}

	New(before, after, lib = "", recname = "")
		{
		super([#VertSplit,
			[#Diff2, after, before, lib, recname, #After, #Before,
				extraControls: AiAgentControl.ApproveButtons, newOnRight?:],
			#(ScintillaAddons, name: feedback, height: 3, wrap:,
				xstretch: 1, ystretch: .1)])
		}

	On_Allow()
		{
		.Window.Result([#allow, feedback: .FindControl(#feedback).Get()])
		}

	On_Deny()
		{
		.Window.Result([#deny, feedback: .FindControl(#feedback).Get()])
		}
	}
