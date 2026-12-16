// Copyright (C) 2019 Suneido Software Corp. All rights reserved worldwide.
Addon_html_edit
	{
	AddLink(table, result, text)
		{
		pos = .GetSelect()
		url = '/' $ table $ result.path $ '/' $ result.name
		namepos = result.name.Find(text)
		text = '[' $ result.name $ "](<" $ url $ ">)"
		.Paste(text)
		.SetSelect(pos.cpMin + 1 + namepos, pos.cpMax - pos.cpMin)
		}

	On_Add_Image_Tag()
		{
		text = .GetSelText()
		table = .Send(#CurrentTable)
		.Paste("![](<suneido:/" $ table $ "/res/" $ text $ ">)")
		}

	On_Bold()
		{
		.insertFormat("**")
		}

	On_Italic()
		{
		.insertFormat('*')
		}

	On_Code()
		{
		.insertFormat('`')
		}

	insertFormat(symbol)
		{
		text = .GetSelText()
		caret = false
		if text is ""
			{
			caret = .GetSelect().cpMin
			.SelectCurrentWord()
			text = .GetSelText()
			if text.Blank?()
				return
			}
		trailing_whitespace = text.Extract("[ \t\r\n]*$")
		text = text.RightTrim()
		size = symbol.Size()
		offset = 0
		pos = .GetSelect()
		atWordEnd = caret is pos.cpMax - trailing_whitespace.Size()
		if .GetRange(pos.cpMin - size, pos.cpMin) isnt symbol or
			.GetRange(pos.cpMax, pos.cpMax + size) isnt symbol
			{
			offset = size
			size = 0
			text = symbol $ text $ symbol
			}

		.SetSelect(pos.cpMin - size, (pos.cpMax - pos.cpMin) + size*2)
		.Paste(text $ trailing_whitespace)
		if atWordEnd
			.SetSelect(pos.cpMin - size + text.Size())
		else
			.SetSelect(pos.cpMin + offset - size, pos.cpMax - pos.cpMin)
		}

	On_Add_Paragraph_Tags()
		{
		}

	On_H1()
		{
		}

	On_H2()
		{
		}

	On_H3()
		{
		}

	On_H4()
		{
		}

	On_P()
		{
		}

	On_LI()
		{
		}

	On_DT()
		{
		}

	On_DD()
		{
		}

	On_PRE()
		{
		}
	}
