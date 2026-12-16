// Copyright (C) 2019 Axon Development Corporation All rights reserved worldwide.
Component
	{
	Name:     #Status
	Xstretch: 1
	New()
		{
		.CreateElement(#div)
		.SetValid()
		.recalc()
		}

	recalc()
		{
		metrics = SuRender().GetTextMetrics(.El, 'M')
		.Ymin = metrics.height + 12/*=padding*/
		.El.SetStyle("line-height", .Ymin $ "px")
		.SetMinSize()
		}

	Set(text)
		{
		.El.innerHTML = XmlEntityEncode(text)
		}

	SetValid(valid = true)
		{
		.SetBkColor(valid ? CLR.ButtonFace : CLR.ErrorColor)
		}

	SetWarning(warn = true)
		{
		.SetBkColor(warn ? CLR.WarnColor : CLR.ButtonFace)
		}

	SetBkColor(color)
		{
		if color is false
			color = CLR.ButtonFace
		.El.SetStyle("background-color", ToCssColor(color))
		}
	}
