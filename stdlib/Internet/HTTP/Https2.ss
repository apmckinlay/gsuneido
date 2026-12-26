// Copyright (C) 2026 Axon Development Corporation All rights reserved worldwide.
class
	{
	Get(url, header = #())
		{
		return .request(#GET, url, "", header)
		}

	Post(url, content = "", header = #())
		{
		return .request(#POST, url, content, header)
		}

	// Direct calls return the response without checking the status.
	CallClass(method, url, content = "", header = #())
		{
		result = .response(method, url, content, header)
		return Object(header: result.header, content: result.content)
		}

	request(method, url, content, header)
		{
		result = .response(method, url, content, header)
		if result.status < 200 or result.status >= 300/*=status*/
			throw "Http." $ method $ " failed: " $ result.header.BeforeFirst('\n')
		return result.content
		}

	response(method, url, content, header)
		{
		Assert(url.Prefix?("https://"), "Https url must have https:// prefix")
		Assert(Object?(header), "Https header argument must be an object")
		return .httpClient(method, url, content, header)
		}

	httpClient(method, url, content, header)
		{
		return HttpClient2(method, url, content, header)
		}
	}
