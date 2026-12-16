// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
Controller
	{
	CallClass(hwnd, code, lib = "", recname = "")
		{
		return Dialog(hwnd, [this, code], keep_size: #AiAgentView,
			closeButton?:, title: "Approve Changes" $ Opt(" - ", lib, ':' $ recname))
		}

	New(code)
		{
		super([#VertSplit,
			[#Vert, [#WndPane, [CodeViewer, code]],
				AiAgentControl.ApproveButtons],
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
