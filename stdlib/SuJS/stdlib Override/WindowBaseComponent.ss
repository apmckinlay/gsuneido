// Copyright (C) 2020 Axon Development Corporation All rights reserved worldwide.
Component
	{
	New()
		{
		.disabledBy = Object()
		.ResetAccels()
		}

	New2()
		{
		}

	GetChildren()
		{
		return [.Ctrl]
		}

	ResetAccels()
		{
		.accels = Object().Set_default(Object())
		}

	SetAccels(accels)
		{
		.accels = Object().Set_default(Object())
		for ac in accels
			.accels[ac.idx][ac.key] = ac.cmd
		}

	GetAccelCmd(ctrl, alt, shift, key)
		{
		idx = (ctrl ? 0x100 : 0) | (alt ? 0x10 : 0) | (shift ? 0x1 : 0)
		return .accels[idx].GetDefault(key.Lower(), false)
		}

	refreshing?: false // combine multiple Refresh
	Refresh()
		{
		if .refreshing?
			return
		.refreshing? = true
		// needed to combine multiple screen refreshes
		// into one to reduce layout reflow
		.refreshTimer = SuDelayed(0, .refresh)
		}

	refreshTimer: false
	refresh()
		{
		.refreshing? = false
		if .Destroyed?()
			return
		.BottomUp(#Recalc)
		}

	// run the delayed refresh before ShowWindow/UpdateWindow to avoid flickering
	RunPendingRefresh()
		{
		if .refreshing?
			{
			.refresh()
			.refreshTimer.Kill()
			return true
			}
		return false
		}

	SetWinSize(w, h)
		{
		if .Ctrl.Xstretch > 0 or .Ctrl.Ystretch > 0
			{
			viewport = SuRender().GetClientRect()
			w = Max(Min(w, viewport.width - 2), .Ctrl.Xmin)
			h = Max(Min(h, viewport.height - 2), .Ctrl.Ymin)
			.SetStyles([width: w $ "px", height: h $ "px"])
			.TopDownWindowResize()
			}
		}

	TopDownWindowResize()
		{
		if .Ctrl.Method?(#TopDown)
			.Ctrl.TopDown(#WindowResize)
		}

	Center()
		{
		viewportRect = SuRender.GetClientRect()
		midXView = (viewportRect.left + viewportRect.right) / 2
		midYView = (viewportRect.top + viewportRect.bottom) / 2
		containerEl = .GetContainerEl()
		rect = SuRender.GetClientRect(.El)
		.SetStyles(
			[
				top: Max(midYView - rect.height / 2, viewportRect.top) $ "px",
				left: Max(midXView - rect.width / 2, viewportRect.left) $ "px"],
			containerEl)
		}

	GetContainerEl()
		{
		return .El
		}

	RegisterActiveWindow()
		{
		.GetContainerEl().AddEventListener(#mousedown, .DoActivate, useCapture:)
		SuRender().RegisterWindow(.UniqueId, this)
		}

	Disable(by)
		{
		.disabledBy.AddUnique(by)
		}

	Enable(by)
		{
		.disabledBy.Remove(by)
		}

	Disabled?()
		{
		return .disabledBy.NotEmpty?()
		}

	DoActivate(event, target = false)
		{
		if target is false
			target = event.target

		// Need to check this because ListEditWindow is a child of its parent Window
		// In this case, both windows will receive the mousedown event
		if .windowContains?(target)
			{
			if .disabledBy.NotEmpty?()
				.detectActivationOnDisabled()

			if not Same?(SuRender().ActiveWindow, this) and
				// need this to block further user actions during ListEditWindow commit
				SuRender().ActiveWindow.Base?(ListEditWindowComponent)
				.EventWithOverlay(#DoActivate)
			else
				{
				.Event(#DoActivate, newFocus: .focusable(target))
				SuRender().Notification.OnWindowActivated(.UniqueId)
				}
			}
		}

	detectActivationOnDisabled()
		{
		info = Object()
		for id in .disabledBy
			if false is window = SuRender().GetRegisteredComponent(id)
				info[id] = "Component not found"
			else
				{
				try
					modal = window.AnchorEl.matches(":modal")
				catch (e)
					modal = e
				info[id] = modal
				}
		Print(#DetectActivationOnDisabled, info)
		.Event(#DetectActivationOnDisabled, info)
		}

	windowContains?(target)
		{
		return .findIf(target)
			{|element, continue?|
			match = 0
			try
				match = Same?(this, element.Window())
			match is 0 ? continue? : match
			}
		}

	focusable(target)
		{
		clicked = .findIf(target)
			{|element, continue?|
			component = false
			try
				{
				tmp = element.Control()
				tmp.UniqueId
				component = tmp
				}
			component is false ? continue? : component
			}
		if clicked isnt false and
			(clicked.Base?(EditComponent) or clicked.Base?(ScintillaComponent))
			return clicked.UniqueId
		return false
		}

	findIf(target, block)
		{
		continue? = #(0)
		forever
			{
			if not Same?(continue?, res = block(target, continue?))
				return res

			newtarget = false
			try
				newtarget = target.parentElement
			if newtarget is false
				return false
			target = newtarget
			}
		}

	UpdateOrder(order, active?)
		{
		.GetContainerEl().SetStyle("z-index", order)
		if active? is true
			{
			SuRender().ActiveWindow = this
			SuRender().Notification.OnWindowActivated(.UniqueId)
			.PlaceActive()
			}
		else if Same?(SuRender().ActiveWindow, this)
			SuRender().ActiveWindow = false
		}

	PlaceActive()
		{
		}

	HighlightDefaultButton(unused)
		{
		}

	Destroy()
		{
		SuRender().UnRegisterWindow(.UniqueId)
		super.Destroy()
		}
	}
