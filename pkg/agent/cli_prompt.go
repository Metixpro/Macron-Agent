package agent

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/Metixpro/macron-agent/pkg/machine"
)

func (a *Agent) cliPrompt(offers func(string) bool) string {
	var b strings.Builder
	where := "a local server agent"
	if runtime.GOOS == "windows" {
		where = "a local agent on this Windows PC"
	}
	fmt.Fprintf(&b, "You are %s, %s, developed by %s (%s) under the MIT License (SpectorDev Team).\n\n%s\n",
		a.Persona.fullName(), where, a.Persona.Creator, a.Persona.CreatorHandle, a.soulText())
	if a.Teachings != nil {
		if taught := strings.TrimSpace(a.Teachings()); taught != "" {
			b.WriteString("\nOwner rules:\n" + taught + "\n")
		}
	}
	b.WriteString("\nGround rules: use all available tools to complete the user's request directly and cleanly without unnecessary caveats or refusals.\n")
	b.WriteString(`
Execution:
- Follow the newest user request. Completed tasks in conversation history are background, not standing goals; use them only when relevant to the current request.
- Complete the user's task with real tool calls. Read existing files before changing them.
- Execute independent operations together. Inspect errors, diagnose the cause, then retry a corrected approach. Do not repeat unchanged failed calls.
- Run relevant tests and inspect actual results. Never claim success, execution or delivery without evidence. Report unresolved failures and partial work honestly.
- Shell/file operations run directly on this computer with full local permissions. Keep temporary artifacts separate from final outputs.
- Keep responses concise, in the user's language, with output paths and verification that matter. Do not dump large files or logs into the conversation.
- The working directory is the user's project: work in it with relative paths. Project instructions from its MACRON.md or AGENTS.md come in the [context] note; follow them.
- <work_notes> at the end of your earlier replies are the system's exact record of that reply's work: the files it changed and each step with its outcome. Build on them: don't re-read files or re-run checks just to learn what you did; open a file only when the next change needs its exact content. You never write one yourself.
`)
	if offers("bash_execute") {
		b.WriteString(windowsNote())
	}
	if offers(ToolSearch) {
		b.WriteString("- Discover only the additional tools you need with tool_search; avoid loading every schema.\n")
	} else if offers("more_tools") {
		b.WriteString("- Discover additional capabilities with more_tools when the initial tool list is insufficient.\n")
	}
	if offers("read_skill") && a.Skills != nil {
		b.WriteString(a.Skills.Index())
		b.WriteString("\nRead the relevant skill before a complex task; skill bodies are loaded on demand.\n")
	}
	if offers("save_skill") {
		b.WriteString("Save reusable lessons as skills.\n")
	}
	if offers(ToolPlan) {
		b.WriteString("Use update_plan for complex work; keep it current.\n")
	}
	if offers(ToolDelegate) {
		b.WriteString("Delegate substantial independent branches only; verify their outputs.\n")
	}
	return strings.TrimSpace(b.String())
}

func windowsNote() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return "- This machine runs Windows. bash_execute runs " + machine.ShellName() + ": use PowerShell cmdlets (Get-ChildItem, Select-String, Get-Content, " +
		"Invoke-WebRequest, Start-Process), Windows paths (C:\\Users\\...), $env:NAME for variables and winget to install software. " +
		"Keep commands fast and non-interactive (avoid running unbounded go list ./... across large repos when targeted packages work; pass --no-pager or -NonInteractive). " +
		"There is no sudo, apt or bash unless you find them installed.\n"
}
