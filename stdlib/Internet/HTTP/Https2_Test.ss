// Copyright (C) 2023 Axon Development Corporation All rights reserved worldwide.
Test
	{
	Test_GetPost()
		{
		mock = Mock(Https2)
		mock.When.request([anyArgs:]).CallThrough()
		mock.When.response([anyArgs:]).CallThrough()
		mock.When.
			httpClient([anyArgs:]).
			Return([status: 200, header: "HTTP/1.1 200 OK", content: #response])
		url = "https://example.com/path"
		header = Object("Api-Key": #token, "Content-Type": "application/json")

		Assert(mock.Eval(Https2.Get, url, :header) is: #response)
		mock.Verify.httpClient(#GET, url, "", header)
		Assert(mock.Eval(Https2.Post, url, #body, :header) is: #response)
		mock.Verify.httpClient(#POST, url, #body, header)
		Assert(mock.Eval(Https2.Get, url) is: #response)
		mock.Verify.httpClient(#GET, url, "", #())
		Assert(mock.Eval(Https2.Post, url) is: #response)
		mock.Verify.httpClient(#POST, url, "", #())
		}

	Test_Status()
		{
		mock = Mock(Https2)
		mock.When.request([anyArgs:]).CallThrough()
		mock.When.response([anyArgs:]).CallThrough()
		mock.When.
			httpClient([anyArgs:]).
			Return(
				[status: 199, header: "HTTP/1.1 199 Other", content: ""],
				[status: 200, header: "HTTP/1.1 200 OK", content: #ok],
				[status: 204, header: "HTTP/1.1 204 No Content", content: ""],
				[status: 299, header: "HTTP/1.1 299 Other", content: #ok],
				[status: 300, header: "HTTP/1.1 300 Multiple Choices", content: ""],
				[status: 502, header: "HTTP/1.1 502 Bad Gateway", content: #error])
		url = "https://example.com/"
		Assert({ mock.Eval(Https2.Get, url) } throws: "Http.GET failed: HTTP/1.1 199")
		Assert(mock.Eval(Https2.Get, url) is: #ok)
		Assert(mock.Eval(Https2.Post, url) is: "")
		Assert(mock.Eval(Https2.Get, url) is: #ok)
		Assert({ mock.Eval(Https2.Get, url) } throws: "Http.GET failed: HTTP/1.1 300")
		Assert({ mock.Eval(Https2.Post, url) }
			throws: "Http.POST failed: HTTP/1.1 502 Bad Gateway")
		}

	Test_DirectCall()
		{
		mock = Mock(Https2)
		mock.When.response([anyArgs:]).CallThrough()
		mock.When.
			httpClient([anyArgs:]).
			Return(
				[status: 400, header: "HTTP/1.1 400 Bad Request\n", content: #error],
				[status: 200, header: "HTTP/1.1 200 OK\n", content: #ok])
		url = "https://example.com/"
		header = #("Api-Key": token)
		Assert(mock.Eval(Https2.CallClass, #POST, url, #body, :header)
			is: #(header: "HTTP/1.1 400 Bad Request\n", content: error))
		mock.Verify.httpClient(#POST, url, #body, header)
		Assert(mock.Eval(Https2.CallClass, #GET, url)
			is: #(header: "HTTP/1.1 200 OK\n", content: ok))
		mock.Verify.httpClient(#GET, url, "", #())
		}

	Test_Errors()
		{
		mock = Mock(Https2)
		mock.When.request([anyArgs:]).CallThrough()
		mock.When.response([anyArgs:]).CallThrough()
		mock.When.httpClient([anyArgs:]).Throw("connection failed")
		Assert({ mock.Eval(Https2.Get, "http://example.com") }
			throws: "Https url must have https:// prefix")
		Assert({ mock.Eval(Https2.Get, "https://example.com", header: #bad) }
			throws: "Https header argument must be an object")
		mock.Verify.Never().httpClient([anyArgs:])
		Assert({ mock.Eval(Https2.Post, "https://example.com", #body) }
			throws: "connection failed")
		}
	}
