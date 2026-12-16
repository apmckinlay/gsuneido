// Copyright (C) 2013 Suneido Software Corp. All rights reserved worldwide.
Controller
	{
	Title: "Business Triggers"
	New()
		{
		super(.layout())
		.data = .FindControl(#ExplorerListView).GetView()
		.triggerCount = .FindControl(#eca_count)
		}

	maxLines: 50
	layout()
		{
		ctrls = [#Vert]
		ctrls.Add([#CenterTitle, .Title])

		msg = EventConditionActions.PermissionToChange()
		readonly = false
		if Object?(msg) and msg.GetDefault(#reason, "") isnt ""
			{
			readonly = true
			ctrls.Add([#Heading2, msg.reason], #Skip)
			}
		ctrls.Add([#ExplorerListView,
				#(ExplorerListModel,
					"event_condition_actions
						rename eca_num to eca_num_new
						sort eca_num_new",
					(eca_num_new)),
				#(Vert,
					(Heading2, "Event:"),
					(Skip, 4),
					(Horz, Skip, eca_event), Skip,
					(Heading2, "Conditions:"),
					(Horz, Skip, (ChooseConditions, name: eca_conditions)), Skip,
					(Heading2, "Actions:"),
					(Skip, 4),
					(Horz, (ChooseActions, name: eca_actions)))
				columns: [#eca_event],
				:readonly,
				columnsSaveName: #event_condition_actions,
				protectField: #eca_protect,
				validField: #eca_valid,
				buttonBar:],
			[#Horz, [#Static, name: #eca_count]])
		return ctrls
		}

	Startup()
		{
		.updateTriggerCount()
		}

	updateTriggerCount()
		{
		color = .countColour(count = .businessTriggerCount())
		.triggerCount.SetColor(color)
		.triggerCount.Set("Max Quota of Business Triggers is " $ .maxLines $
			", Currently Have: " $ count)
		}

	businessTriggerCount()
		{
		return QueryCount(#event_condition_actions)
		}

	countColour(rptCount)
		{
		fivePercent = (.maxLines * .05).Round(0) /*= red when less than 5% to limit */
		return (.maxLines - rptCount) <= fivePercent ? CLR.red : ""
		}

	ChooseConditions_SourceFields()
		{
		return EventConditionActions.GetEventSourceFields(.data.Get().eca_event)
		}

	ChooseActions_ActionList()
		{
		return EventConditionActions.Actions(.data.Get().eca_event)
		}

	ExplorerListView_RecordChanged(member, data/*unused*/)
		{
		if member is #eca_event
			{
			.FindControl(#eca_conditions).SetChooseFieldList()
			.FindControl(#eca_actions).SetActionList()
			}
		}

	ExplorerListView_AllowInsert()
		{
		if overLimit? = .businessTriggerCount() >= .maxLines
			.AlertInfo(.Title, "Max Quota of Records reached (" $ .maxLines $ ')')
		return not overLimit?
		}

	ExplorerListView_AfterDelete(rec/*unused*/)
		{
		.updateTriggerCount()
		}

	ExplorerListView_AfterSave(rec/*unused*/)
		{
		.updateTriggerCount()
		}

	ExplorerListView_EntryLoaded()
		{
		.data.Dirty?(false)
		}

	Destroy()
		{
		ServerEval("Has_ECA_Event.ResetCache")
		super.Destroy()
		}
	}
