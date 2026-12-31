// Copyright Suneido Software Corp. All rights reserved.
// Governed by the MIT license found in the LICENSE file.

package builtin

import (
	"fmt"
	"path/filepath"

	. "github.com/apmckinlay/gsuneido/core"
	"github.com/apmckinlay/gsuneido/llm"
	"github.com/apmckinlay/gsuneido/util/dnum"
)

// @immutable
type suAgent struct {
	ValueBase[suAgent]
	agent    *llm.Agent
	th       *Thread
	callback Value
}

var _ = builtin(AiAgent, "(baseURL :string, apiKey :string, model :string, callback, prompt :string = '') :unknown")

func AiAgent(th *Thread, args []Value) Value {
	guardSandbox(th, "AiAgent")
	baseURL := ToStr(args[0])
	apiKey := ToStr(args[1])
	model := ToStr(args[2])
	callback := args[3]
	prompt := ToStr(args[4])
	callback.SetConcurrent()
	t2 := th.NewChild()
	th.Call(callback, StrVal(model), EmptyStr)

	a := &suAgent{
		th:       t2,
		callback: callback,
		agent: llm.NewAgent(th, baseURL, apiKey, model, prompt,
			requestCallback(t2, callback), newSandbox()),
	}
	return a
}

// @immutable
type suToolApproval struct {
	ValueBase[suToolApproval]
	approval *llm.ToolApproval
}

var _ Value = (*suToolApproval)(nil)

func (ta *suToolApproval) Equal(other any) bool {
	return ta == other
}

func (ta *suToolApproval) Lookup(_ *Thread, method string) Value {
	return toolApprovalMethods[method]
}

func (*suToolApproval) SetConcurrent() {
	// safe: wraps thread-safe llm.ToolApproval
}

var _ Value = (*suAgent)(nil)

func (a *suAgent) Equal(other any) bool {
	return a == other
}

func (a *suAgent) Lookup(_ *Thread, method string) Value {
	return agentMethods[method]
}

func (a *suAgent) SetConcurrent() {
	// ok since immutable
}

// requestCallback is used by requests, which run on their own goroutine.
// It logs errors from the callback and continues
// because there is no caller to handle them, so a panic would exit.
func requestCallback(th *Thread, callback Value) llm.OutFn {
	fn := outputCallback(th, callback)
	return func(what, data string, approval *llm.ToolApproval) {
		st := th.GetState()
		defer func() {
			if e := recover(); e != nil {
				LogUncaught(th, "AiAgent callback", e)
				th.RestoreState(st)
				if approval != nil {
					approval.Deny("") // otherwise it could wait forever
				}
			}
		}()
		fn(what, data, approval)
	}
}

func outputCallback(th *Thread, callback Value) llm.OutFn {
	return func(what, data string, approval *llm.ToolApproval) {
		if approval == nil {
			th.Call(callback, StrVal(what), StrVal(data))
			return
		}
		ta := &suToolApproval{approval: approval}
		th.Call(callback, StrVal(what), StrVal(data), ta)
	}
}

var agentMethods = methods("agent")
var toolApprovalMethods = methods("toolapproval")

var _ = method(toolapproval_Allow, "(text :string = '') :void")

func toolapproval_Allow(this Value, text Value) Value {
	this.(*suToolApproval).approval.Allow(ToStr(text))
	return nil
}

var _ = method(toolapproval_Deny, "(text :string = '') :void")

func toolapproval_Deny(this Value, text Value) Value {
	this.(*suToolApproval).approval.Deny(ToStr(text))
	return nil
}

var _ = method(toolapproval_Before, "() :string")

func toolapproval_Before(this Value) Value {
	return StrVal(this.(*suToolApproval).approval.Before)
}

var _ = method(toolapproval_After, "() :string")

func toolapproval_After(this Value) Value {
	return StrVal(this.(*suToolApproval).approval.After)
}

var _ = method(agent_Input, "(input :string, files = #()) :void")

func agent_Input(th *Thread, this Value, args []Value) Value {
	input := ToStr(args[0])
	files, ok := args[1].ToContainer()
	if !ok {
		files = SuObjectOf(args[1])
	}
	if files.NamedSize() != 0 {
		panic("AiAgent.Input: files must be a list of file names")
	}
	var attachments []llm.ContentPart
	var names []string
	totalSize := 0
	for i := 0; i < files.ListSize(); i++ {
		file := ToStr(files.ListGet(i))
		if file == "" {
			continue
		}
		path, err := sandboxPath(th, "AiAgent.Input", file)
		if err != nil {
			th.ReturnThrow = true
			return SuStr(err.Error())
		}
		attachment, size, err := llm.ReadAttachment(path)
		if err != nil {
			th.ReturnThrow = true
			return StrCat("AiAgent.Input: ", filepath.Base(file), ": ", err.Error())
		}
		totalSize += size
		if totalSize > llm.MaxTotalAttachmentSize {
			th.ReturnThrow = true
			return SuStr("AiAgent.Input: attachments exceed the 25 MB total limit")
		}
		attachments = append(attachments, attachment)
		names = append(names, filepath.Base(file))
	}
	if len(names) > 0 {
		if input != "" {
			input += "\n\n"
		}
		if len(names) == 1 {
			input += "Attached file: " + names[0]
		} else {
			input += "Attached files (in attachment order):"
			for i, name := range names {
				input += fmt.Sprintf("\n%d. %s", i+1, name)
			}
		}
	}
	this.(*suAgent).agent.Input(input, attachments...)
	return nil
}

var _ = method(agent_Interrupt, "() :void")

func agent_Interrupt(this Value) Value {
	this.(*suAgent).agent.Interrupt()
	return nil
}

var _ = method(agent_SetModel, "(model :string) :void")

func agent_SetModel(this, model Value) Value {
	this.(*suAgent).agent.SetModel(ToStr(model))
	return nil
}

var _ = method(agent_GetModel, "() :string")

func agent_GetModel(this Value) Value {
	return SuStr(this.(*suAgent).agent.GetModel())
}

var _ = method(agent_SetEffort, "(level :string) :void")

func agent_SetEffort(this, level Value) Value {
	this.(*suAgent).agent.SetEffort(ToStr(level))
	return nil
}

var _ = method(agent_GetResponseModel, "() :string")

func agent_GetResponseModel(this Value) Value {
	return SuStr(this.(*suAgent).agent.GetResponseModel())
}

var _ = method(agent_ClearHistory, "() :void")

func agent_ClearHistory(this Value) Value {
	this.(*suAgent).agent.ClearHistory()
	return nil
}

var _ = method(agent_LoadConversation, "(filename :string) :true")

func agent_LoadConversation(th *Thread, this Value, args []Value) Value {
	guardSandbox(th, "AiAgent.LoadConversation")
	a := this.(*suAgent)
	err := a.agent.LoadConversation(ToStr(args[0]),
		outputCallback(a.th, a.callback))
	if err != nil {
		th.ReturnThrow = true
		return StrCat("LoadConversation: ", err.Error())
	}
	return True
}

var _ = method(agent_Usage, "() :false|number")

func agent_Usage(this Value) Value {
	usage := this.(*suAgent).agent.LastUsage()
	if usage == nil {
		return False
	}
	return IntVal(usage.TotalTokens)
}

var _ = method(agent_Cost, "() :number")

func agent_Cost(this Value) Value {
	return SuDnum{Dnum: dnum.FromFloat(this.(*suAgent).agent.TotalCost())}
}

var _ = method(agent_Close, "() :void")

func agent_Close(this Value) Value {
	a := this.(*suAgent)
	// the callback may still be using the thread, so don't close it till after
	a.agent.Close(a.th.Close)
	return nil
}
