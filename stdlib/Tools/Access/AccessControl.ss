// Copyright (C) 2000 Suneido Software Corp. All rights reserved worldwide.
CommandParent
	{
	Name:          #Access
	last_button:   false
	select_button: false
	new_button:    false
	data:          false
	New(@args)
		{
		super(.makecontrols(args))
		.data = .Vert.Scroll.Border.Data
		.data.SetProtectField(.protectField)
		.data.AddObserver(.Access_RecordChange)

		for ctrl in .Vert.Horz.HorzEven.GetChildren()
			if ctrl.Name.Has?(#New)
				.new_button = ctrl

		.status = .Vert.GetDefault(#Status, FakeObject(Set:, GetValid:))

		.Setup()
		.lock = AccessLock(this, false)
		.loopedAddons = AccessLoopAddonManager(this)

		.saveOnlyLinked = args.Member?(#saveOnlyLinked) and args.saveOnlyLinked is true
		.protect = args.GetDefault(#protect, false) is true
		.allowSubTableSelect =
			args.Member?(#subTableSelect) and args.subTableSelect is true
		.subTableConfig = args.GetDefault(#subTableConfig, #())

		.Window.AddValidationItem(this)

		.model.Plugins_Init()

		if args.GetDefault(#fromMultiView, false) is false
			{
			.Load_initial_record(args)
			.initDefaultSelect(args)
			.Load_initial_record(args)
			.SetDefaultStatus()
			}
		keys = .model.GetKeyField().Split(',')
		.attachmentsManager = AttachmentsManager(.model.GetQuery(), keys)
		}

	initDefaultSelect(args)
		{
		selName = AccessSelectMgr.DefaultSelectName(this, .Title.BeforeFirst(" - Access"),
			.query)
		.SetSelectMgr(selName, args)
		.setInitialWhere(fromNew?:)
		}

	setInitialWhere(fromNew? = false)
		{
		.ApplySelects(fromNew?)
		}

	SetDefaultStatus()
		{
		.status.SetDefaultMsg(.selectMgr.UsingDefaultFilter?()
			? 'initial Select applied - for more details click on "Select"'
			: "")
		}

	accessGoTo: false
	ApplySelects(fromNew? = false, _accessGoTo? = false)
		{
		.accessGoTo = accessGoTo?
		where = SelectRepeatControl.BuildWhere(.sf, .Select_vals)
		whereStr = .sf.Joins(where.joinflds) $ where.where
		// .subtables is NOT constructed when we FIRST initialize the screen
		// need to skip it.
		// NOTE: this will be an issue IF we ever descide to allow subtables to be part
		// of the initial select, which we currently do NOT allow.
		if not fromNew? and .allowSubTableSelect is true
			whereStr $= .subtables.Where(this, false)
		.SetWhere(whereStr, quiet:)
		return true
		}

	Startup()
		{
		super.Startup()
		.setFocusToLocate()
		}

	Load_initial_record(args)
		{
		.start_last? = false
		if args.Member?(#startLast) and args.startLast is true
			{
			.start_last? = true
			.On_Last()
			}
		else if args.Member?(#startNew) and args.startNew is true
			.On_New()
		else
			.On_First()

		// the following is necessary for when the table is empty
		if .protect and .record is false or ReadOnlyAccess(this) is true
			.data.SetReadOnly(true)
		}

	locate_status: false
	setFocusToLocate()
		{
		if .HasLocate?() and not .newrecord?
			{
			.locate.SelectAll()
			SetFocus(.locate.EditHwnd())
			}
		}

	Commands: (
		(New, "Ctrl+N"),
		(Edit, "Alt+E"),
		(First, "Alt+F"),
		(Prev, "Alt+P"),
		(Next, "Alt+N"),
		(Last, "Alt+L"),
		(Select, "Alt+S"),
		(Locate, "Ctrl+L"),
		(NextTab, "Ctrl+Tab"),
		(PrevTab, "Shift+Ctrl+Tab")
		)
	Setup()
		{
		.locate = .Vert.Horz.Locate
		.select = false
		.edit_button = class
			{
			Pushed?(unused) { return false }

			Grayed(unused) { return false }

			GetEnabled() { return false }

			SetEnabled(unused) { return false }
			}
		if not .linked?
			{
			.edit_button = .Vert.Horz.HorzEven.Edit
			.select_button = .Vert.Horz.HorzEven.Select
			}
		.first_button = .Vert.Horz.HorzEven.First
		.last_button = .Vert.Horz.HorzEven.Last
		.prev_button = .Vert.Horz.HorzEven.Prev
		.next_button = .Vert.Horz.HorzEven.Next
		}

	makecontrols(args)
		{
		.types = AccessTypes(args)
		.model = AccessModel(args, .types.DynamicTypes)
		.validField = args.GetDefault(#validField, false)
		.warningField = args.GetDefault(#warningField, false)
		.protectField = args.GetDefault(#protectField, false)
		.historyFields = args.GetDefault(#historyFields, false)
		.Addons = AddonManager(this, args.GetDefault(#addons, #()))
		.nextNumber = AccessNextNum(this, args.GetDefault(#nextNum, false))
		.ControlFillin = ControlFillin(this, layout = .SetupControls(args))
		return layout
		}

	SetupControls(args)
		{
		.setTitles(args)
		.option = args.GetDefault(#option, #Access)
		.menus = RecordMenuManager(.protectField, .option, .historyFields, ctrl: this,
			warningField: .warningField)
		.set_customization()
		custom_screen = not args.GetDefault(#excludeCustomize?, false)
			? .customIcon
			: false
		return [#Vert,
			.title isnt ""
				? [#CenterTitle, .title,
					titleLeftCtrl: args.GetDefault(#titleLeftCtrl, false),
					:custom_screen]
				: #(Skip, 0),
			[#Scroll,
				[#Border,
					[#Record, .control_ob(args),
						custom: .customFields, accessControl:], border: 5]],
			[#Horz,
				.get_buttons(.new_button_control(args), .menus.Current, .menus.Global,
					args),
				.model.GetLocateLayout()],
			#(Skip, 2),
			#Status]
		}

	customKey: false
	GetAccessCustomKey() // message send from BrowseControl
		{
		return .customKey
		}

	set_customization()
		{
		.customKey = .BuildCustomKey(.option, .title)
		.customFields = Customizable.GetCustomizedFields(.customKey)
		.customIcon = .customKey isnt false
		}

	BuildCustomKey(option, title)
		{
		return option isnt #Access and option isnt "" and title isnt ""
			? title $ " ~ " $ option
			: false
		}

	setTitles(args)
		{
		.title = args.Member?(#title) ? args.title : .query
		// need to do the following to ensure the width isnt governed by the
		// length of the query string (Static control for title).
		if args.Member?(#dynamicTypes)
			.title = args.title
		.Title = .title $ " - Access"
		}

	GetTitle()
		{
		return .title
		}

	control_ob(args)
		{
		switch args.Size(list:)
			{
		case 1: // just query
			control = [#Vert]
			if .types.DynamicTypes is false
				control.Add(@.fields)
		case 2: // single control
			control = args[1]
		default: // form
			control = [#Form].Add(@args.Values(list:)[1..])
			}
		return control
		}

	getter_fields()
		{
		return .model.GetFields()
		}

	getter_sf()
		{
		return .model.GetSelectFields()
		}

	Getter_Option() // used by Select presets
		{
		return .option
		}

	new_button_control(args)
		{
		newbutton = #(Button, "&New", tip: "Ctrl+N", xstretch: 1)
		if args.Member?(#newOptions)
			types = args.newOptions
		else
			types = .types.DynamicTypeList(omitTypes:)
		if Object?(types) and types.Size() > 1
			newbutton = [#MenuButton, #New, types, name: #New]
		return newbutton
		}

	linked?: false
	get_buttons(newbutton, current_menu, global_menu, args)
		{
		.linked? = args.Member?(#linked?) and args.linked? is true
		buttons = [#HorzEven,
			newbutton,
			#(EnhancedButton, text: First, tip: "Alt+F", buttonStyle:, mouseEffect:),
			#(EnhancedButton, text: Prev, tip: "Alt+P", buttonStyle:, mouseEffect:),
			#(EnhancedButton, text: Next, tip: "Alt+N", buttonStyle:, mouseEffect:),
			#(EnhancedButton, text: Last, tip: "Alt+L", buttonStyle:, mouseEffect:),
			[#MenuButton, #Current, current_menu, sendParents?:]]
		if .linked?
			return buttons
		buttons = buttons.Add(
			#(EnhancedButton, text: Edit, tip: "Alt+E",
				buttonStyle:, mouseEffect:), at: 2)
		buttons = buttons.Add(
			#(EnhancedButton, text: "Select...", tip: "Alt+S",
				buttonStyle:, mouseEffect:), at: 7)
		return buttons.Add([#MenuButton, #Global, global_menu])
		}

	record: false
	RecordSet?() // false when setdata is not called, like on an empty readonly table
		{
		return .record isnt false
		}

	original_record: false
	BeforeRecord(x) // default sends message
		{
		.Send(#Access_BeforeRecord, x)
		.Addons.Send(#BeforeRecord, x)
		}

	lastSetDataTime: false
	setdata(x, newrec = false)
		{
		// need to flush references to old linked browses before any data gets set
		.linkedBrowses = Object()
		.Send(#Access_BeforeLoadingRecord, x)
		.types.DetectTypeChange(newrec, x, .change_type)
		.model.NotifyObservers(#before_setdata)
		.nextNumber.SetData(x, newrec)
		.BeforeRecord(x)
		.record = x
		.model.SetKeyQuery(.record)
		.original_record = x.Copy()
		if .protectField isnt false
			.record[.protectField]
		if newrec
			Customizable.SetRecordDefaultValues(.customKey, .record, .protectField)
		CustomizeField.SetFormulas(.customKey, .record, .protectField)
		.data.Set(.record)
		.record_change_members = false
		.Send(#Access_SetRecord, :x)
		.model.Plugins_Execute(access: this, member: #setdata,
			pluginType: #AccessObservers)
		.newrecord? = newrec
		if .new_button isnt false and .new_button.Method?(#Pushed?)
			.new_button.Pushed?(newrec)
		if .protect
			.data.SetReadOnly(true)
		.setWarnings()
		.model.NotifyObservers(#setdata)
		.lastSetDataTime = Date()
		if not newrec
			.view_mode()
		.loopedAddons.Start()
		}

	change_type(typename, control)
		{
		.title = typename
		.Vert.CenterTitle.Set(.title)
		.set_customization()
		.Vert.Remove(1)
		.Vert.Insert(1,
			[#Scroll,
				[#Border, [#Record, control, custom: .customFields],
					border: 5]])
		.data = .Vert.Scroll.Border.Data
		.data.SetProtectField(.protectField)
		.data.AddObserver(.Access_RecordChange)
		.ResetCommands()
		}

	newrecord?:   false
	// we need this new_setdata? flag for cases where we want setdata to get done
	// in the On_New method, like delete and restore
	new_setdata?: false
	On_New(@args)
		{
		rec = []
		if ReadOnlyAccess(this) is true or not .Save() or .protect or
			false is AllowInsertRecord?(rec, .protectField)
			return
		sameType? = .types.SetCurrentType(args)
		// return if already on new non-dirty record AND type hasn't changed
		if .newNonDirtyRecord?(sameType?)
			return

		.c.Rewind()
		.setdata(rec, newrec:)
		.data.SetReadOnly(false)
		.types.ApplyStickyValues(.record)
		.set_position_button_state('?')
		.Send(#Access_NewRecord, data: .data.Get())
		.fillinFields(args.GetDefault(#fillinData, false))
		.data.Dirty?(rec.forceDirty is true)
		.FocusFirst(.Vert.Scroll.Hwnd, custom: .customFields)
		.edit_button.Pushed?(true)
		.Send(#Access_AfterNewRecord, .data)
		.loopedAddons.Stop()
		}

	newNonDirtyRecord?(sameType?)
		{
		return sameType? and .newrecord? and not .data.Dirty?() and not .new_setdata?
		}

	fillinFields(fillinData)
		{
		if fillinData is false
			return
		fields = fillinData.Member?(#fillinSequence)
			? fillinData.fillinSequence
			: fillinData.Members()
		data = .GetData()
		for field in fields
			{
			// FillinField will return false if it fails to set the Control.
			// This can be due to the specified Field not existing on the actual layout,
			// IE: Internal fields
			if not .ControlFillin.FillinField(field, fillinData, data)
				data[field] = fillinData[field]
			.Record_NewValue(field, data[field])
			}
		data.forceDirty = fillinData.GetDefault(#forceDirty, false)
		}

	On_Edit()
		{
		if ReadOnlyAccess(this) is true or .protect or .edit_button.GetEnabled() is false
			return
		.edit_button.SetEnabled(false)
		if .protectField isnt false
			{
			protect = .data.GetField(.protectField)
			if String?(protect) and protect isnt ""
				{
				Alert(protect, "Reason Protected", .Window.Hwnd, MB.ICONINFORMATION)
				.edit_button.SetEnabled(true)
				return
				}
			}
		.toggleEdit()

		// could be entering or leaving edit mode
		// can get called multiple times
		// e.g. when you try to save an invalid record
		.Send(#Access_FinishOnEdit)
		.edit_button.SetEnabled(AccessProtect.AllowEdit?(.data, .protect, .protectField))
		}

	toggleEdit()
		{
		if .data.GetReadOnly() is true
			{
			focused? = .data.HasFocus?()
			.edit_mode()
			if not focused?
				.FocusFirst(.Vert.Scroll.Hwnd, custom: .customFields)
			}
		else
			{
			.Save() // does view_mode
			if .data.GetReadOnly() is false // save failed
				.edit_button.Pushed?(true)
			else
				{
				.new_button.Pushed?(false)
				.loopedAddons.Start()
				}
			}
		}

	view_mode()
		{
		if .linked?
			return
		.data.SetReadOnly(true)
		.edit_button.Pushed?(false)
		.edit_button.SetEnabled(AccessProtect.AllowEdit?(.data, .protect, .protectField))
		.lock.Unlock()
		.kill_valid_timer()
		}

	edit_mode(noReload = false)
		{
		if .linked?
			return
		// reload record in case record has been changed by another user
		// while this user viewing record (must be done BEFORE lock)
		if false is noReload and not .Reload()
			{
			.AlertInfo(.title, "The current record has been deleted.")
			return
			}

		if not .lock.Trylock()
			return

		if .validField isnt false
			.record[.validField]

		.edit_button.Pushed?(true)
		.data.SetReadOnly(false)
		.loopedAddons.Stop()
		}

	GetLockKey()
		{
		return .model.GetLockKey(.record)
		}

	On_First()
		{
		.get(#Next, #On_New, #first)
		}

	On_Last()
		{
		.get(#Prev, #On_New, #last)
		}

	On_Next()
		{
		.get(#Next, #On_Last)
		// TODO: don't really need to do On_Last
		// since if Next fails you're already on last
		}

	On_Prev()
		{
		.get(#Prev, #On_First)
		// TODO: don't really need to do On_First
		// since if Prev fails you're already on first
		}

	get(dir, onfail, firstlast = '?')
		{
		if not .Save()
			return
		if #(first, last).Has?(firstlast)
			.c.Rewind()
		Transaction(read:)
			{|t|
			x = .c[dir](t)
			}
		if x is false
			{
			.beep()
			// need to check if table is empty without select
			// in this case, we don't want to give the message
			if .showNoRecordFound?(onfail)
				{
				.noRecordFound(dir)
				// if last record that matches current select gets deleted, need to create
				// new record in case user cancels out of the Select
				if #deleted isnt .CheckDeleted(quiet:)
					return
				}
			this[onfail]()
			return
			}
		.firstRead? = false
		.setdata(x)
		.set_position_button_state(firstlast)
		}

	beep() // so tests can override
		{
		Beep()
		}

	showNoRecordFound?(onfail)
		{
		return .select is true and not .model.TableEmpty?() and
			(.firstRead? is true or onfail is #On_New)
		}

	noRecordFound(dir)
		{
		position = dir is #Prev ? #first : (dir is #Next ? #last : '?')
		.set_position_button_state(position)
		selected = .Select_vals.DeepCopy()
		.Select_vals.Each({ it.check = false })
		.subtables.Clear()
		msg = .recordsExist is true
			? "Current record does not match the current select.\r\n" $
				"Please use First/Last to navigate to other records that do."
			: "No records found that match the current select"
		// this should act like a latch. once it's used, reset it back to false once used
		.recordsExist = false

		Alert(msg, .title, flags: MB.ICONINFORMATION)

		.SetWhere("")
		// re-open the select
		.Defer(uniqueID: #reopen_select_dialog)
			{
			// need the orig select to close first
			// NOTE: this does NOT keep the subtable checks, only the header checks
			.On_Select(selected)
			}
		}

	set_position_button_state(position)
		{
		if .last_button is false
			return
		.last_button.Grayed(position is #last)
		.next_button.Grayed(position is #last)
		.first_button.Grayed(position is #first)
		.prev_button.Grayed(position is #first)
		}

	On_Go()
		{
		if not .HasLocate?() or not .Save() or (locate = .locate.Get().locate) is "" or
			(by = .locate.Get().locateby) is "" or not .model.GetLocateKeys().Member?(by)
			return
		.AccessGoto(.model.GetLocateKey(by), locate)
		.setFocusToLocate()
		}

	AccessGoto(field, value)
		{
		if ((false is field = .model.FindGotoField(field)) or not .Save())
			return

		.set_position_button_state('?')
		x = false
		value = DatadictEncode(field, value)
		// 10281 - handle 'invalid query' exception only, see catch.
		// This is needed for queries that have sort on rule field or
		// non-indexed field (cursor throws exception)
		try
			{
			// locate a record that matches our select
			.c.Seek(field, value)
			Transaction(read:)
				{|t|
				x = .c.Next(t)
				// need to try forward, AND back
				// .c.Seek could have taken us to the end of the cursor
				// in which case .c.Next(t) would ALWAYS return false
				}
			if x is false
				Transaction(read:)
					{|t|
					x = .c.Prev(t)
					// found a record
					}
			if x isnt false
				{
				if x[field] is value
					{
					// current record matches record found
					.setdata(x)
					.firstRead? = false
					return
					}
				// a record IS found, but current one does not match.
				// want to change the alert message, but GoTo/Locate still need to work
				.recordsExist = true
				}
			// Need to ensure that Both Drill Downs and Locate still work correctly
			// if we get here it does not matter if a record was found or not,
			// the current record is not what we are looking for so we still need to
			// trip the locate validation in.
			if .invalidLocate?(value)
				{
				// if locate was used, but current record does not match
				// stay on current record, and show locate as invalid
				.showTipForInvalidLocate(x, field, value)
				return
				}
			// else Drill Down was used and need to ensure we call gotoWithoutSelect
			}
		catch (err/*unused*/, "invalid query")
			{
			} // fall through
		.gotoWithoutSelect(field, value)
		}

	invalidLocate?(value)
		{
		return .HasLocate?() and value isnt "" and not .locate.Valid?()
		}

	showTipForInvalidLocate(x, field, value)
		{
		if x isnt false and String(x[field]).Prefix?(String(value))
			.locateTip("Matches more than one record")
		else
			.locateTip("No matching records")
		}

	gotoWithoutSelect(field, value)
		{
		if false isnt y = .model.LookupRecord(field, value)
			.setdata(y)
		else
			.On_Last()
		}

	locateTip(msg)
		{
		.locate.BalloonTip(msg)
		}

	getter_keyquery()
		{
		return .model.GetKeyQuery()
		}

	On_Current_Save()
		{
		.Save()
		}

	// IMPORTANT: there was an issue with linked browses getting out of sync due
	// to the browse being cleared BEFORE the access had successfully deleted the
	// header record. In order to prevent these types of issues, this method should
	// either:
	// - successfully delete the record and load the next/new one OR
	// - reload the record to ensure consistency and prevent potentially multiple
	//		"bad" states after an attempted delete
	On_Current_Delete(@unused)
		{
		if .notAbleToDelete()
			{
			.failedDelete()
			return
			}
		.data.Dirty?(false)
		.invalid? = false
		errMsg = ""
		.Send(#AccessBeforeDeleting)
		curData = .GetData()
		Transaction(update:)
			{|t|
			// errMsg can be:
			// '' 				- no error, delete success
			// false 			- key exception error, has been alerted
			// non-empty string	- other errors
			errMsg = .deleteCurrentRecord(t)
			}
		if errMsg isnt ""
			.failedDelete(errMsg)
		else
			.deleteRecordAttachments(curData)
		}

	deleteRecordAttachments(rec)
		{
		.attachmentsManager.QueueDeleteRecordFiles(rec)
		.deleteOldAttachments()
		}

	failedDelete(msg = "Delete failed")
		{
		if msg isnt false
			.AlertError("Current Delete", msg)
		if not ReadOnlyAccess(this) and not .protect
			.Reload()
		}

	RecordConflict?(x, quiet? = false)
		{
		return RecordConflict?(.original_record, x, .fields, .Window.Hwnd, :quiet?)
		}

	notAbleToDelete()
		{
		if .readOnlyAccess() is true or false is .Send(#Access_AllowDelete) or
			not .RecordSet?()
			return true
		if not .EditMode?()
			{
			if not .lock.Trylock()
				return true
			// TODO: this should be around the deleting
			// otherwise someone could lock it between our unlock and our delete
			// although they'd have to do it at exactly the wrong time
			.lock.Unlock()
			}
		if false is AccessProtect.AllowDelete?(this, .record, .protect, .protectField,
			.newrecord?)
			return true
		return .model.NotifyObservers(#delete) is false
		}

	readOnlyAccess() // for tests
		{
		return ReadOnlyAccess(this)
		}

	deleteCurrentRecord(t)
		{
		errMsg = ""
		KeyException.TryCatch(block:
			{
			deleted? = false
			if not .newrecord?
				if ((x = .CheckDeleted(t, quiet:)) is #deleted)
					deleted? = true
				else if .RecordConflict?(x)
					errMsg = "Another user has modified this record"
			if errMsg is ""
				errMsg = .deleteCurrentRecordFn(t, deleted?)
			},
		catch_block:
			{|e|
			errMsg = .getDeleteErrMsg(e)
			if not t.Ended?()
				t.Rollback()
			})
		return errMsg
		}

	deleteCurrentRecordFn(t, deleted?)
		{
		errMsg = ""
		.Send(#AccessBeforeDelete, :t)
		.model.Before_Delete(t, x: .GetData())
		if .newrecord? or deleted?
			{
			t.Complete()
			.new_setdata? = true
			if .start_last?
				.On_Last()
			else
				.On_First()
			.new_setdata? = false
			}
		else
			{
			if .saveOnlyLinked isnt true and 0 is t.QueryDo("delete " $ .keyquery)
				errMsg = "Delete failed"
			.Send(#AccessAfterDelete, :t)
			t.Complete()
			.Send(#AccessAfterDeleting)
			.On_Next()
			}
		return errMsg
		}

	getDeleteErrMsg(e)
		{
		if e.Has?("blocked by foreign key") and "" isnt (msg = .showForeignKeyUsage())
			errMsg = "This record can not be deleted. " $ msg
		else
			{
			errMsg = false // KeyException generates its own alert
			KeyException(e, action: #delete)
			}
		return errMsg
		}

	showForeignKeyUsage()
		{
		return .model.ForeignKeyUsage(.data.Get())
		}

	On_Current_Restore()
		{
		if .record is false or false is .Send(#Access_AllowRestore)
			return
		.model.NotifyObservers(#restore)
		.RestoreAttachmentFiles()
		if .newrecord?
			{
			// have to simulate New button click.  If dynamic types are
			// used then we must translate " " to "_" in the menu choice
			// in order to simulate the MenuButton click
			.data.Dirty?(false)
			.new_setdata? = true
			.On_New(.types.GetTypeName())
			.new_setdata? = false
			.Send(#Access_Restore, newrecord:)
			.kill_valid_timer()
			return
			}
		if not .Reload()
			{
			Alert("The current record has been deleted.", title: "Current Restore",
				flags: MB.ICONERROR)
			return
			}
		.kill_valid_timer()
		.data.Dirty?(false)
		.data.SetAllValid()
		.Send(#Access_Restore, newrecord: false)
		}

	Reload(forceViewMode = false)
		{
		if .newrecord?
			return true
		edit? = .EditMode?()
		x = Query1(.keyquery)
		if x isnt false
			{
			.setdata(x)
			if edit? and not forceViewMode
				.edit_mode(noReload:)
			}
		return x isnt false
		}

	On_Current_Print()
		{
		if not Suneido.GetDefault(#user_roles, #()).Has?(#admin)
			{
			.AlertInfo("Current Print",
				"You must be in the admin role to use Current > Print")
			return
			}

		if .record is false
			return
		CurrentPrint(.record, .Window.Hwnd, .base_query, Display(.Parent)[..-2],
			excludeFields: .GetExcludeSelectFields())
		}

	PrintReport(reportClass, data = false, permission = false, additionalArgs = false)
		{
		if permission isnt false and AccessPermissions(permission) isnt true
			{
			.AlertInfo(.title, "You do not have permission for this option")
			return
			}

		if not .SaveFor("Print " $ reportClass.AccessTitle $ " on")
			return

		args = [data is false ? .GetData() : data]
		if additionalArgs isnt false
			args.Merge(additionalArgs)
		ToolDialog(.Window.Hwnd, reportClass(@args))
		.Reload()
		}

	On_Current_Reason_Protected()
		{
		AccessProtect.ReasonProtected(this, .protectField, .showForeignKeyUsage())
		}

	On_Current_View_Warnings()
		{
		if "" isnt warnings = .checkFieldRule(true, .warningField)
			.AlertWarn(.Title $ " Warnings", warnings.Replace("; ", ";\r\n"))
		else
			.AlertInfo(.Title, "No warnings provided")
		}

	set_select_button_state()
		{
		if .select_button isnt false
			.select_button.Pushed?(.select)
		}

	On_Select(setSelectVals = false)
		{
		if not .Save()
			return
		BookLog("Access Select Start")
		.set_select_button_state()
		SelectControl(this, .selectMgr.Name(),
			defaultButton: .start_last? ? #Last : #First,
			noUserDefaultSelects?: .accessGoTo, :setSelectVals)
		BookLog("Access Select End")
		}

	firstRead?:   false
	recordsExist: false
	SetWhere(where, quiet/*unused*/ = false, hwnd/*unused*/ = false,
		extraMsg/*unused*/ = "")
		{ // called by Select
		.select = where > ""
		.Defer(.set_select_button_state, uniqueID: #select_button_state)

		preQuery = .GetQuery()
		.model.AddMoreToQuery(where)
		if preQuery isnt .GetQuery()
			.types.ClearStickyFieldValues()
		.SetDefaultStatus()
		.firstRead? = true
		return true
		}

	ModifyWhere(where)
		{
		k = .getKey()
		.SetWhere(where)
		.firstRead? = true
		.recordsExist = false
		.AccessGoto(@k)
		if .firstRead? is true // no records matched
			{
			.noRecordFound('?')
			return
			}
		// so that the Select... button will give up it's blue rectangle correctly when
		// closing the select dialog
		.Defer(uniqueID: #select_button_state)
			{
			SetFocus(.select_button.Hwnd)
			.set_select_button_state()
			}
		}

	getKey()
		{
		field = .model.GetKeyField()
		// apm - what if field is composite?
		return [field, .data.GetField(field)]
		}

	getter_c()
		{
		return .model.GetCursor()
		}

	ChangeQuery(query)
		{
		.model.SetQuery(query)
		if .start_last?
			.On_Last()
		else
			.On_First()
		}

	getter_query()
		{
		return .model.GetQuery()
		}

	invalid?:              false
	valid_timer:           false
	record_change_members: false
	Access_RecordChange(member)
		{
		if .valid_timer is false
			{
			.record_change_members = [member]
			.valid_timer = Defer(.record_change)
			}
		else if Object?(.record_change_members)
			.record_change_members.AddUnique(member)
		else
			.record_change_members = [member]

		.model.Plugins_Execute(access: this, :member, pluginType: #AccessObservers)
		data = .data.Get(excludeHandleFocus:)
		.model.Plugins_Execute(:data, :member, hwnd: .Window.Hwnd, query: .keyquery,
			pluginType: #Observers)
		}

	record_change()
		{
		// handle case where AccessControl destroyed and Delayed function still called
		if .record_change_members is false
			{
			.kill_valid_timer()
			return
			}
		if .invalid?
			.check_valid()
		else
			.setWarnings()
		.kill_valid_timer()
		.Send(#Access_RecordChange, .record_change_members)
		.record_change_members = false
		}

	Record_NewValue(field, value)
		{
		if .fields.Has?(field)
			{
			.model.Plugins_Execute(data: .data is false ? false : .data.Get(),
				:field, hwnd: .Window.Hwnd, query: .keyquery, pluginType: #AfterField)
			.Send(#Access_AfterField, field, value)
			}
		}

	GetTableName()
		{
		return .model.GetTableName()
		}

	AllowCustomTabs?()
		{
		tabs = .FindControl(#Tabs)
		return tabs isnt false ? tabs.Customizable? : false
		}

	Valid?()
		{
		return .check_valid()
		}

	check_valid(evalRule? = false)
		{
		if not .data.Dirty?()
			return true

		// Use RecordControl's Valid to poll controls
		if ((invalid_fields = .data.Valid()) isnt true)
			return .setInvalidFields(invalid_fields)

		if "" isnt errCustom =
			CustomizeField.CheckCustomFields(.customFields, .data, .protectField)
			return .setInvalidFields(errCustom)

		//check valid field to determine if record is valid.
		if "" isnt stat = .checkFieldRule(evalRule?, .validField)
			return .setInvalidFields(stat)

		.invalid? = false
		.setWarnings()
		return true
		}

	checkFieldRule(evalRule?, field)
		{
		if field is false
			return ""
		return evalRule? is true
			? .data.Get().Eval(Global("Rule_" $ field))
			: .data.GetField(field)
		}

	setInvalidFields(msg)
		{
		if not .invalid?
			{
			.invalid? = true
			.beep()
			}
		.invalid_status(msg)
		return false
		}

	invalid_status(msg)
		{
		.status.Set(msg, invalid:)
		}

	setWarnings()
		{
		stat = .checkFieldRule(true, .warningField)
		.status.Set(stat, normal: stat is "", warn: stat isnt "")
		}

	On_Save()
		{
		.Save()
		}

	SaveForAndToggleEdit(action, trackActionResult = false)
		{
		addonVals = Object()
		.Addons.Send(#Before_SaveForAndToggleEdit, addonVals)
		if false is .SaveFor(action)
			return trackActionResult ? #(save: false, edit: false) : false

		if false is .SetEditMode()
			return trackActionResult ? #(save:, edit: false) : false

		.Addons.Send(#After_SaveForAndToggleEdit, addonVals)
		return trackActionResult ? #(save:, edit:) : true
		}

	SaveFor(action)
		{
		if .NewRecord?() and not .data.Dirty?()
			{
			.AlertInfo(action.Replace(" (on|to)$", ""),
				"Can't " $ action $ " an empty new record")
			return false
			}
		return .Save()
		}

	Save()
		{
		if ReadOnlyAccess(this)
			return true

		if false is .Send(#Access_SavePreCheck)
			return false
		// if no record has loaded yet, we don't want to be calling view_mode
		// which calls protect rule which can potentially trigger next num rules
		// Also, no need to leave edit mode if on new record
		// and user hasn't done anything
		if .record isnt false and true isnt msg = .data.CheckPendingEdits()
			return .setInvalidFields(msg)
		if .record is false or (.newrecord? and not .data.Dirty?())
			return true
		if true is result = .save()
			{
			.view_mode()
			.nextNumber.Confirm()
			}
		return result
		}

	lastSaveTime: false
	save()
		{
		if not .data.Dirty?()
			return true

		.record_change_without_delay()

		if false is .check_valid(evalRule?:)
			{
			.model.NotifyObservers(#accessInvalid)
			return false
			}
		if true isnt msg = .nextNumber.Renew() // in case reservation has expired
			{
			.AlertWarn("Next Number", msg)
			return false
			}

		// update orig and new record members in temp members in case
		// an error occurs during the save, only update the real members
		// at the end of this method when the transaction has completed
		.temp_original_record = 0
		.temp_newrecord? = .newrecord?

		if not .EditMode?()
			{
			if false isnt debug = Suneido.GetDefault(#RecordNotInEditMode, false)
				{
				SuneidoLog("INFO: Record Not In Edit Mode",
					params: [firstChangeMember: debug.member],
					calls: debug.callstack)
				Suneido.Delete(#RecordNotInEditMode)
				}
			ProgrammerError("Access dirty, not in edit mode (" $ .title $ ')')
			}

		if false is .Send(#AccessBeforeSaving)
			return false
		if false is .saveWithKeyExceptionTran()
			return false

		return .afterSave()
		}

	saveWithKeyExceptionTran()
		{
		errMsgOb = Object()
		try
			return KeyExceptionTransaction()
				{|t|
				data = .GetData()
				.menus.UpdateHistory(data, .newrecord?)
				result = .Send(#AccessBeforeSave, :t)
				.Addons.Collect(#SaveValid, data, .GetOriginal(), t).Each()
					{
					if it > ""
						errMsgOb.Add(it)
					}
				if result isnt false
					result = .do_save(t)
				if result is false or result is #deleted or errMsgOb.NotEmpty?()
					{
					if not t.Ended?()
						t.Rollback()
					if errMsgOb.NotEmpty?()
						.AlertError("", errMsgOb.Join('\n'))
					return false
					}
				if result is true
					.Send(#AccessAfterSave, :t)
				if t.Ended?()
					return false
				.lastSaveTime = Date()
				}
		catch (unused, "interrupt: KeyException")
			return false
		}

	do_save(t)
		{
		result = true
		if .saveOnlyLinked isnt true
			result = .save_record(t)
		else if not .newrecord? // still check if record has been deleted
			result = Record?(.CheckDeleted(t)) ? true : #deleted
		else if .saveOnlyLinked is true and .newrecord?
			.temp_newrecord? = false
		return .notifyAfterSave(result, t)
		}

	save_record(t)
		{
		result = true
		if .newrecord?
			.save_output(t)
		else
			result = .save_update(t)
		return result
		}

	notifyAfterSave(result, t)
		{
		if result is true
			if false is .model.NotifyObservers(#save, t)
				result = false
			else if false is (.temp_original_record = t.Query1(.keyquery))
				SuneidoLog(
					"ERROR: AccessControl.do_save - can't get original record:" $ "\r\n" $
						"keyquery: " $ .keyquery, calls:)
		if result is true
			.temp_newrecord? = false
		return result
		}

	afterSave()
		{
		// use temp original record because we only want to set original record
		// if save successfully makes it through the transaction
		if .temp_original_record isnt 0
			.original_record = .temp_original_record
		.newrecord? = .temp_newrecord?
		.model.NotifyObservers(#after_save)
		.data.Dirty?(false)
		.Send(#AccessAfterSaving)
		.deleteOldAttachments()
		return true
		}

	deleteOldAttachments()
		{
		.attachmentsManager.ProcessQueue()
		}

	RestoreAttachmentFiles()
		{
		.attachmentsManager.ProcessQueue(restore?:)
		for browse in .linkedBrowses
			if Instance?(browse) and not browse.Destroyed?() and
				browse.Method?(#RestoreAttachmentFiles)
				browse.RestoreAttachmentFiles()
		}

	QueueDeleteAttachmentFile(newFile, oldFile, name, action)
		{
		return .attachmentsManager.QueueDeleteFile(newFile, oldFile, .GetData(), name,
			action)
		}

	linkedBrowses: ()
	RegisterLinkedBrowse(browseCtrl, name/*unused*/)
		{
		// NEED TO BE CAREFULL, at this point browseCtrl is NOT fully constructed yet
		if .linkedBrowses.Readonly?()
			.linkedBrowses = Object()

		.linkedBrowses.AddUnique(browseCtrl)
		}

	BrowseAlreadyRegistered(browseCtrl)
		{
		return .linkedBrowses.Has?(browseCtrl)
		}

	Access_Save()
		{
		return .Save()
		}

	// returns 'deleted' if deleted, otherwise the record
	CheckDeleted(t = false, quiet = false)
		{
		DoWithTran(t)
			{|tran|
			x = tran.Query1(.keyquery)
			}

		if x is false
			{
			if not quiet
				Alert("Access: can't get record to update", title: #Error,
					flags: MB.ICONERROR)
			// return deleted so that the user can get off the screen but the
			// access does not try to save any browses or explorer list views
			return #deleted
			}
		return x
		}

	save_output(t)
		{
		t.QueryOutput(.base_query, .record)
		.types.SetStickyValues(.record)
		.model.SetKeyQuery(.record)
		}

	save_update(t)
		{
		if ((x = .CheckDeleted(t)) is #deleted)
			return #deleted
		// NOTE: original_record should only be false
		// if the lookup failed earlier (an assertion failure)
		if .original_record is false
			SuneidoLog("AccessControl.save_update - original_record is false")
		else if .RecordConflict?(x)
			return false
		x.Update(.record)
		.model.SetKeyQuery(.record)
		return true
		}

	Status(status)
		{
		if .status.GetValid()
			.status.Set(status)
		}

	GetFields()
		{
		return .fields
		}

	GetKeys()
		{
		return .model.GetKeys()
		}

	GetExcludeSelectFields()
		{
		return .model.GetExcludeSelectFields()
		}

	NewRecord?()
		{
		return .newrecord?
		}

	GetOriginal() // used by KeyFieldControl
		{
		return .original_record
		}

	GetQuery()
		{
		return .query
		}

	GetKeyQuery()
		{
		return .keyquery
		}

	GetTransQuery()
		{
		return .query
		}

	getter_base_query()
		{
		return .model.GetBaseQuery()
		}

	GetBaseQuery()
		{
		return .base_query
		}

	Locate?(available = true)
		{
		.locate_status = available
		}

	HasLocate?()
		{
		return .locate_status isnt false
		}

	GetData()
		{
		return .data.Get()
		}

	GetCurrentSelectedData()
		{
		return .GetData()
		}

	GetControl(field)
		{
		return .data.GetControl(field)
		}

	GetRecordControl()
		{
		return .data
		}

	AccessObserver(fn, at = false)
		{
		.model.AddObserver(fn, at)
		}

	RemoveAccessObserver(fn)
		{
		.model.RemoveObserver(fn)
		}

	SetVisible(visible?)
		{
		super.SetVisible(visible?)
		.loopedAddons.Subscriber(enabled?: visible?)
		}

	SetReadOnly(readOnly)
		{ // pre:		readOnly is a Boolean value
		// post:	this is readOnly iff readOnly is true
		Assert(Boolean?(readOnly), "Access SetReadOnly: not boolean")
		.protect = readOnly
		.data.SetReadOnly(readOnly)
		}

	subtables: false
	SetSelectMgr(selectName, args)
		{
		// set initial select if any
		.selectMgr = AccessSelectMgr(args.GetDefault(#select, #()),
			name: selectName)

		if .select_button isnt false
			.selectMgr.LoadSelects(.GetSelectFields().Fields)

		.subtables = AccessSubtables(dynamic?: .types.DynamicTypes isnt false)
		}

	UseSubTableFilters?()
		{
		return .allowSubTableSelect is true
		}

	// this is ONLY to be used if the Control on the SelectControl needs
	// to be different that the control in the List
	SubTablesConfig()
		{
		return .subTableConfig
		}

	SetSubtableSelectMgr(fields, saveName)
		{
		.subtables.SetSubtableSelectMgr(fields, saveName)
		}

	SetSubtableSelectFields(columns, availableColumns, saveName)
		{
		return .subtables.SetSubtableSelectFields(columns, availableColumns, saveName)
		}

	SubTables_Select_vals()
		{
		return .subtables.Select_vals()
		}

	SubTables_Where(selectControls = false)
		{
		return .allowSubTableSelect is true ? .subtables.Where(this, selectControls) : ""
		}

	subTableSelectHelper: class
		{
		Name: false
		New(.columns, .query, .linkField, .Name, .saveName, .parent)
			{
			}

		Parent()
			{
			return .parent
			}

		GetColumnsSaveName()
			{
			return .saveName
			}

		GetColumns()
			{
			return .columns
			}

		GetQuery()
			{
			return .query
			}

		GetBaseQuery()
			{
			return .query
			}

		GetLinkedQuery()
			{
			return .query
			}

		GetLinkField()
			{
			return .linkField
			}
		}
	GetLinkedBrowseTabs()
		{
		// We use a special class that combines all dynamic type columns if in multi-view
		if .types.DynamicTypes isnt false and .Send(#InMultiView) is true
			{
			subTableSelect = .types.DynamicTypes.subTableSelectHelper
			helper = new .subTableSelectHelper(subTableSelect.filterCols,
				subTableSelect.subQuery,
				subTableSelect.linkField,
				subTableSelect.nameField,
				subTableSelect.saveSelectName,
				.Parent)
			return Object(0: Object(browse: helper, name: #General))
			}

		// We have the tab names here.
		// We want to use the tab names as it should make it clear to the
		// user which item the filters are going to apply to
		names = #("Line Items")
		if false isnt tabs = .FindControl(#Tabs)
			{
			for (i = 0; i < tabs.GetAllTabCount(); i += 1)
				tabs.ConstructAndSetTab(i)
			names = tabs.GetAllTabNames()
			}

		return .buildLinkedBrowseObject(tabs, names)
		}

	buildLinkedBrowseObject(tabs, names)
		{
		linked = Object()
		// .linkedBrowses is in the order the tabs were constructed, not the order they
		// appear on the screen
		// using tabs.GetAllTabNames to determine the order we should use when
		// showing the SelectRepeate Controls
		for browse in .linkedBrowses
			{
			// This name is used to display to the users on the SelectControl
			name = tabs is false ? "Line Items" : tabs.TabNameFromChild(browse)
			if false is idx = names.Find(name)
				throw "Tab " $ name $ " does not exist"

			// Handle if a tab has more than one browse on it
			// append the table name
			if linked.Member?(idx)
				{
				// need to be carefull here, this will have the same idx as an already
				// existing item.
				//TOD: handle if there are more than 10, this currently does not exist
				while linked.Member?(idx)
					idx += 0.1/*=increment*/

				// If the tab has more than one browse, append the Table Name
				linked[idx] = Object(:browse,
					name: name $ " - " $
						Tables.GetTable(QueryGetTable(browse.GetQuery()),
							"Name"))
				continue
				}
			linked[idx] = Object(:browse, :name)
			}
		return linked
		}

	IgnoreLinkedBrowseType(linkedBrowseNameName)
		{
		if .types.DynamicTypes is false
			return false
		if not .types.DynamicTypes.Member?(#ignoreLinked)
			return false
		if not .types.DynamicTypes.ignoreLinked.Member?(linkedBrowseNameName)
			return false
		return .types.DynamicTypes.ignoreLinked[linkedBrowseNameName]
		}

	Getter_Select_vals()
		{
		return .selectMgr.Select_vals()
		}

	SetSelectVals(select_vals)
		{
		// on MultiViewControl, the VirtualList_ExtraWhere is kicking in
		// .subTables.SetSubTableSelectVals
		// which is WHY we do NOT handle subtables here
		// also SelectControl is the other place that calls this, it too handles
		// .subTables.SetSubTableSelectVals
		.selectMgr.SetSelectVals(select_vals, .GetSelectFields())
		}

	SetSubTableSelectVals(saveName, conditions)
		{
		.subtables.SetSubTableSelectVals(saveName, conditions)
		}

	SetSelect(selects)
		{
		.selectMgr.Reset(selects)
		.setInitialWhere(fromNew?:)
		.Send(#SelectControl_Changed)
		}

	GetSelectFields()
		{
		return .sf
		}

	// so MultiView > Access > embedded/linked virtual list use its own select mgr name
	OverrideSelectManager?()
		{
		return false
		}

	On_Count()
		{
		if false isnt q = .GetQuery()
			.GetCount(.title, q)
		}

	GetCount(title, query)
		{
		count = ""
		Working("Getting Count...")
			{
			count = QueryCount(query)
			}
		if "" isnt count
			.AlertInfo(title, "Count: " $ count)
		}

	On_Global(option)
		{
		BookLog("Access Global " $ option)
		.menus.On_Global(option, .Window.Hwnd)
		}

	On_Current(option)
		{
		if option is #Delete
			return
		BookLog("Access Current " $ option)
		.menus.On_Current(option, .GetData(), this)
		}

	On_Locate()
		{
		if .HasLocate?()
			SetFocus(.locate.EditHwnd())
		}

	Dirty?(dirty = "")
		{
		.data.Dirty?(dirty)
		}

	EditMode?()
		{
		return not .data.GetReadOnly()
		}

	SetEditMode()
		{
		if not .EditMode?()
			.On_Edit()
		return .EditMode?()
		}

	SetMainRecordField(field, value)
		{
		.data.SetField(field, value)
		}

	ConfirmDestroy()
		{
		if ReadOnlyAccess(this)
			return true

		.Send(#Access_ConfirmDestroy)

		// this will be used in CloseWindowConfirmation
		// to log if the changes are discarded
		Suneido.AccessRecordDestroyed = .getKey()

		// This must be done before valid checking
		.record_change_without_delay(destroying:)

		if false is .check_valid()
			.model.NotifyObservers(#accessInvalid)

		// Save was being done in Destroy.  Moved here so user could fix
		// duplicate keys before the Destroy is done.
		return ((not .data.Dirty?()) or (.invalid? is false)) and .Save()
		}

	record_change_without_delay(destroying = false)
		{
		// make sure the current field gets into record_change_members
		hwnd = .getFocus()
		.ClearFocus()
		// if destroying don't need to keep focus, and it causes problems
		if not destroying
			.setFocus(hwnd)

		// clear valid timer first to ensure delayed record_change does not get done
		.kill_valid_timer()

		// because of delay in observer, make sure the recordchange message is sent
		if .record_change_members isnt false
			{
			.Send(#Access_RecordChange, .record_change_members)
			.record_change_members = false
			}
		}

	getFocus()
		{
		return GetFocus()
		}

	setFocus(hwnd)
		{
		SetFocus(hwnd)
		}

	old_accels: false
	kill_valid_timer()
		{
		if .valid_timer isnt false
			{
			.valid_timer.Kill()
			.valid_timer = false
			}
		}

	CloseWindowConfirmation()
		{
		if Boolean?(result = .Send(#Access_CloseWindowConfirmation))
			return result
		return true
		}

	Destroy()
		{
		.loopedAddons.Subscriber()
		Suneido.AccessRecordDestroyed = ""
		.lock.Unlock()
		.c.Close()
		if .select_button isnt false
			{
			.selectMgr.SaveSelects()
			.subtables.SaveSelects()
			}
		.Window.RemoveValidationItem(this)
		.kill_valid_timer()
		.nextNumber.PutBack()
		super.Destroy()
		}
	}
