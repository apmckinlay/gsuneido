// Copyright (C) 2002 Suneido Software Corp. All rights reserved worldwide.
DrawTracker
	{
	New(hwnd/*unused*/, .item)
		{
		}

	MouseUp(x, y)
		{
		return (.item)(x, y)
		}
	}
