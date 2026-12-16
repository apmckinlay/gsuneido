// Copyright (C) 2026 Suneido Software Corp. All rights reserved worldwide.
_RecordControl
	{
	CheckPendingEdits()
		{
		// Preserve normal publication of the currently focused field first.
		.HandleFocus()

		fields = Object()
		for field, controls in .ctrls
			for ctrl in controls
				if ctrl.CheckPendingEdit?() and .data[field] isnt ctrl.Get()
					fields.AddUnique(field)

		if fields.Empty?()
			return true

		return 'Some field edits have not been applied: ' $
			fields.Map(PromptOrHeading).Join(', ') $
			'. Review each listed field, then leave the field and save again.'
		}
	}