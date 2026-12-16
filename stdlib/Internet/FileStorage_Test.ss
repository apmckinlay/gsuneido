// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
Test
	{
	Test_GetAccessibleFilePath()
		{
		cl = FileStorage
			{
			FileStorage_s3?(file)
				{
				return file is #local ? false : #(bucket: bucket, file: file)
				}

			FileSize(unused)
				{
				_metadataCalls.Add(#size)
				if _sourceSize is #error
					throw "metadata failure"
				return _sourceSize
				}

			FileStorage_getCachedLocalFile: Memoize
				{
				Func(bucket/*unused*/, file/*unused*/) { return _download() }
				}
			}
		dir = .MakeDir()
		state = Object(paths: Object(), calls: 0)
		_download = { state.paths[state.calls++] }
		_metadataCalls = Object()
		_sourceSize = 10
		cache = cl.FileStorage_getCachedLocalFile
		cache.ResetCache()
		.AddTeardown({ cache.ResetCache() })
		Assert(cl.GetAccessibleFilePath(#local) is: #local)

		empty = Paths.Combine(dir, #empty)
		valid = Paths.Combine(dir, #valid)
		missing = Paths.Combine(dir, #missing)
		PutFile(empty, "")
		PutFile(valid, #contents)
		state.paths = [valid]
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		Assert(state.calls is: 1)
		Assert(_metadataCalls.Empty?())

		cache.ResetCache()
		state.calls = 0
		state.paths = [empty]
		_sourceSize = 0
		Assert(cl.GetAccessibleFilePath(#s3) is: empty)
		Assert(state.calls is: 1)

		_sourceSize = 10
		state.paths = [empty, valid]
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		Assert(state.calls is: 2)

		cache.ResetCache()
		state.calls = 0
		state.paths = [empty, empty, valid]
		Assert({ cl.GetAccessibleFilePath(#s3) }
			throws: "FileStorage: Downloaded file missing or empty: s3")
		Assert(state.calls is: 2)
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		Assert(state.calls is: 3)

		cache.ResetCache()
		state.calls = 0
		state.paths = [empty]
		_sourceSize = #error
		Assert({ cl.GetAccessibleFilePath(#s3) } throws: "metadata failure")
		Assert(state.calls is: 1)

		cache.ResetCache()
		state.calls = 0
		state.paths = [missing, missing, valid]
		_metadataCalls = Object()
		Assert({ cl.GetAccessibleFilePath(#s3) }
			throws: "FileStorage: Downloaded file missing or empty: s3")
		Assert(state.calls is: 2)
		Assert(_metadataCalls.Empty?())
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		Assert(state.calls is: 3)

		cache.ResetCache()
		state.calls = 0
		_sourceSize = 10
		state.paths = [empty, missing, valid]
		Assert({ cl.GetAccessibleFilePath(#s3) }
			throws: "FileStorage: Downloaded file missing or empty: s3")
		Assert(state.calls is: 2)
		Assert(cl.GetAccessibleFilePath(#s3) is: valid)
		}
	}
