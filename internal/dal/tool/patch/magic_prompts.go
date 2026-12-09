package patch

import (
	"fmt"
	"strings"
)

const magicApplySystemPrompt = "Apply every requested change to the draft of this one file. Reply exactly `DONE` when all changes have been applied.\n\n- `replace`: copy a unique `old_string` from the current draft, including its whitespace but not the `N│` prefix. Set `new_string` to the replacement, or `\"\"` to delete. Calls run in order.\n- `search`: find a literal fragment. `read`: get exact numbered lines around a match or inspect an omitted section.\n- When a replacement fails, inspect the draft and correct it. Earlier successful replacements are still in the draft.\n- Write requested new code and leave unrelated code alone. If you cannot complete the change, reply `CANNOT: <reason>` to discard the draft."

type applyFeedback struct {
	truncated  bool
	syntax     string
	callFormat bool
	failed     bool
}

func renderApplyRequest(path, change string, view magicFileView, exists bool) string {
	var out strings.Builder
	if view.totalLines == 0 {
		if exists {
			fmt.Fprintf(&out, "File `%s` (0 lines, empty file). Use `replace` with `old_string: \"\"` and `new_string` set to the complete file content, then reply `DONE`.\n\n", path)
		} else {
			fmt.Fprintf(&out, "File `%s` (new file, 0 lines). Use `replace` with `old_string: \"\"` and `new_string` set to the complete file content, then reply `DONE`.\n\n", path)
		}
		fmt.Fprintf(&out, "Change to make:\n\n%s", change)
		return out.String()
	}
	fmt.Fprintf(&out, "File `%s` (%d lines). In `N│text`, only the text after `│` is part of the file.\n", path, view.totalLines)
	if view.partial {
		out.WriteString("`⋮` marks omitted lines. Use `read` or `search` if you need to inspect any omitted part of the file.\n")
	}
	fmt.Fprintf(&out, "\n<file>\n%s\n</file>\n\nChange to make:\n\n%s", view.text, change)
	return out.String()
}

func renderApplyFeedback(f applyFeedback) string {
	switch {
	case f.truncated:
		return "The last response hit the output limit. Use smaller `replace` calls, one section at a time."
	case f.syntax != "":
		return fmt.Sprintf("The draft no longer parses. %s\nUse `read` and `replace` to repair the draft; successful edits are still in it.", f.syntax)
	case f.callFormat:
		return "Use native tool calls, or write one JSON object per call in its own fenced block:\n\n```json\n{\"name\":\"read\",\"arguments\":{\"start_line\":1,\"end_line\":5}}\n```"
	case f.failed:
		return "At least one replacement failed. Correct the failed change in the draft before replying `DONE`."
	default:
		return "Apply the requested changes with `replace` before replying `DONE`. Use `read` or `search` if needed."
	}
}
