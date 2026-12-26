// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Test_PackActions()
		{
		.check(#())
		.check(#((action: 'Foo', args: (1, 2, (a: 3)), uniqueId: 5)))

		// shallow responses are packed as is, records stay records
		ob = Object(Record(a: 1))
		res = Unpack(SuJsWebSocketServer.PackActions(ob))
		Assert(res.extra isSize: 0)
		Assert(Record?(res.ob[0]))
		Assert(FlatObject.Build(res) is: ob)

		// deep responses fall back to FlatObject
		deep = .nest(15)
		res = Unpack(SuJsWebSocketServer.PackActions(deep))
		Assert(res.extra isSize: 0)
		deep = .nest(20)
		res = Unpack(SuJsWebSocketServer.PackActions(deep))
		Assert(res.extra.Size() > 0)
		// Display because is (Equal) has its own nesting limit
		Assert(Display(FlatObject.Build(res)) is: Display(deep))
		}

	check(ob)
		{
		Assert(FlatObject.Build(Unpack(SuJsWebSocketServer.PackActions(ob))) is: ob)
		}

	nest(n) // n levels of objects including the outer one
		{
		ob = x = Object()
		for ..n - 1
			x = x[0] = Object()
		return ob
		}
	}