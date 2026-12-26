// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Test_getApiKey()
		{
		getApiKey = AiAgentControl.AiAgentControl_getApiKey
		providers = Object()
		.SpyOn(Contributions).Return(providers)
		Assert(getApiKey("environment-key") is: "environment-key")
		Assert({ getApiKey("") } throws: "SoleContribution: no definition")

		providers.Add(function() { false })
		Assert({ getApiKey("") } throws: "did not provide an OpenRouter API key")
		providers[0] = function() { "contributed-key" }
		Assert(getApiKey("") is: "contributed-key")

		providers.Add(function() { "another-key" })
		Assert({ getApiKey("") } throws: "SoleContribution: multiple definitions")
		}

	Test_formatTime()
		{
		formatTime = AiAgentControl.AiAgentControl_formatTime
		Assert(formatTime(0) is: "")
		Assert(formatTime(1) is: "1s")
		Assert(formatTime(59) is: "59s")
		Assert(formatTime(60) is: "1m")
		Assert(formatTime(61) is: "1m 1s")
		Assert(formatTime(3599) is: "59m 59s")
		Assert(formatTime(3600) is: "60m")
		Assert(formatTime(3661) is: "61m 1s")

		Assert(formatTime(0.2) is: "")
		Assert(formatTime(0.5) is: "1s")
		Assert(formatTime(59.4) is: "59s")
		Assert(formatTime(59.5) is: "1m")
		Assert(formatTime(60.4) is: "1m")
		Assert(formatTime(60.5) is: "1m 1s")
		}

	Test_efforts()
		{
		list = AiAgentControl.AiAgentControl_efforts()
		Assert(list.Has?(AiAgentControl.AiAgentControl_defaultEffort))
		reasoning? = list.Size() > 1
		for level in #(none, minimal, low, medium, high, xhigh, max)
			Assert(list.Has?(level) is: reasoning?)
		}

	Test_modelName()
		{
		modelName = AiAgentControl.AiAgentControl_modelName
		// routed sub-model in parentheses, e.g. via typesafe/jev-router
		Assert(modelName("typesafe/jev-router (anthropic/claude-haiku-5.5)")
			is: "typesafe/jev-router")
		Assert(modelName("openrouter/auto (x/y)") is: "openrouter/auto")
		// plain model
		Assert(modelName("google/gemini-3.8-flash") is: "google/gemini-3.8-flash")
		Assert(modelName("") is: "")
		}

	Test_setModel()
		{
		ctrl = Mock()
		mock = Mock(AiAgentControl)
		mock.When.modelName([any:]).CallThrough()
		mock.When.FindControl(#model).Return(ctrl)

		// routed model: the button shows the requested model, not the sub-model
		mock.Eval(AiAgentControl.AiAgentControl_setModel,
			"typesafe/jev-router (anthropic/claude-haiku-5.5)")
		ctrl.Verify.Set("typesafe/jev-router")
		Assert(mock.AiAgentControl_selectedModel is: "typesafe/jev-router")

		// a model that is not in the list is ignored, e.g. the resolved name
		mock.Eval(AiAgentControl.AiAgentControl_setModel,
			"deepseek/deepseek-v4.1-flash")
		ctrl.Verify.Never().Set("deepseek/deepseek-v4.1-flash")
		}

	Test_approvalTarget()
		{
		mock = Mock(AiAgentControl)
		mock.When.FindControl(#webView).Return(Mock())
		appendMd = AiAgentControl.AiAgentControl_appendMd
		for summary in #("**Create Code** `stdlib` `Tools/AI` `FolderExample`",
			"**Create Code** `stdlib` `RootExample`",
			"**Edit Code** `stdlib` `ExistingExample` `replace-lines` line: `1`")
			{
			mock.Eval(appendMd, [summary $ "\n```suneido\nfunction () {}\n```", #tool])
			Assert(mock.AiAgentControl_editLib is: #stdlib)
			Assert(mock.AiAgentControl_editName is: summary.Extract(`\w+Example`))
			}

		// output is not a new tool call
		mock.Eval(appendMd, ["", #tool])
		Assert(mock.AiAgentControl_editLib is: #stdlib)

		// other tools should not use the previous target
		mock.Eval(appendMd, ["**Execute** update `Foo()`", #tool])
		Assert(mock.AiAgentControl_editLib is: "")
		Assert(mock.AiAgentControl_editName is: "")
		}
	}
