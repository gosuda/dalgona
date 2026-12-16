package failure

import (
	"encoding/json/v2"
	"strconv"
	"strings"
)

const ReasonMissingLocal = "failure case unavailable: local metadata is invalid"

func ReportText(record Record) string {
	tool := record.Tool
	if tool == "" {
		tool = "runtime"
	}
	title := "[dalgona-failure:v1:" + record.Fingerprint + "] " + record.Product + " " + record.Version + " " + string(record.Class) + " " + tool
	title = truncateUTF8(title, 240)
	var out strings.Builder
	out.WriteString("Title: " + title + "\n\n")
	out.WriteString("Automated failure report prepared by " + record.Product + ".\n")
	out.WriteString("Fingerprint: " + record.Fingerprint + "\n")
	out.WriteString("Product: " + record.Product + "\n")
	out.WriteString("Version: " + record.Version + "\n")
	out.WriteString("OS: " + record.OS + "\n")
	out.WriteString("Architecture: " + record.Arch + "\n")
	out.WriteString("Failure class: " + string(record.Class) + "\n")
	out.WriteString("Tool: " + tool + "\n")
	out.WriteString("Details withheld: " + boolText(record.ContentFree) + "\n")
	out.WriteString("\nError:\n" + indentBlock(escapeReportText(record.Error, false)) + "\n")
	out.WriteString("\nStack:\n" + indentBlock(stackText(record.Stack)) + "\n")
	out.WriteString("\nTool arguments excerpt:\n" + indentBlock(escapeReportText(record.Args, false)) + "\n")
	out.WriteString("\nTool output excerpt:\n" + indentBlock(escapeReportText(record.Output, false)) + "\n")
	out.WriteString("\nFailing-step attachment (JSON):\n" + indentBlock(attachmentText(record.FailingStep)) + "\n")
	body := out.String()
	if len(body) <= 32768 {
		return body
	}
	shrunk := record
	for _, shrink := range []func(Record) Record{withoutOutput, withoutArgs, withoutError, withoutStack} {
		shrunk = shrink(shrunk)
		body = renderReport(shrunk)
		if len(body) <= 32768 {
			return body
		}
	}
	return truncateUTF8(body, 32768)
}

func renderReport(record Record) string {
	tool := record.Tool
	if tool == "" {
		tool = "runtime"
	}
	title := truncateUTF8("[dalgona-failure:v1:"+record.Fingerprint+"] "+record.Product+" "+record.Version+" "+string(record.Class)+" "+tool, 240)
	var out strings.Builder
	out.WriteString("Title: " + title + "\n\n")
	out.WriteString("Automated failure report prepared by " + record.Product + ".\n")
	out.WriteString("Fingerprint: " + record.Fingerprint + "\n")
	out.WriteString("Product: " + record.Product + "\n")
	out.WriteString("Version: " + record.Version + "\n")
	out.WriteString("OS: " + record.OS + "\n")
	out.WriteString("Architecture: " + record.Arch + "\n")
	out.WriteString("Failure class: " + string(record.Class) + "\n")
	out.WriteString("Tool: " + tool + "\n")
	out.WriteString("Details withheld: " + boolText(record.ContentFree) + "\n")
	out.WriteString("\nError:\n" + indentBlock(escapeReportText(record.Error, false)) + "\n")
	out.WriteString("\nStack:\n" + indentBlock(stackText(record.Stack)) + "\n")
	out.WriteString("\nTool arguments excerpt:\n" + indentBlock(escapeReportText(record.Args, false)) + "\n")
	out.WriteString("\nTool output excerpt:\n" + indentBlock(escapeReportText(record.Output, false)) + "\n")
	out.WriteString("\nFailing-step attachment (JSON):\n" + indentBlock(attachmentText(record.FailingStep)) + "\n")
	return out.String()
}

func withoutOutput(record Record) Record {
	record.Output = ""
	return record
}

func withoutArgs(record Record) Record {
	record.Args = ""
	return record
}

func withoutError(record Record) Record {
	record.Error = ""
	return record
}

func withoutStack(record Record) Record {
	record.Stack = nil
	return record
}

func maskFailingStep(step *FailureStep, masker Masker) *FailureStep {
	if step == nil {
		return nil
	}
	encoded, err := json.Marshal(step)
	if err != nil {
		unavailable := UnavailableStep(ReasonMaskingFailed)
		return &unavailable
	}
	masked, err := masker.MaskWithError(string(encoded))
	if err != nil {
		unavailable := UnavailableStep(ReasonMaskingFailed)
		return &unavailable
	}
	var decoded FailureStep
	if err := json.Unmarshal([]byte(masked), &decoded); err != nil {
		unavailable := UnavailableStep(ReasonMaskingFailed)
		return &unavailable
	}
	return &decoded
}

func boolText(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func indentBlock(text string) string {
	if text == "" {
		return "    (none)"
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = "    " + line
	}
	return strings.Join(lines, "\n")
}

func stackText(frames []Frame) string {
	if len(frames) == 0 {
		return "(none)"
	}
	lines := make([]string, 0, len(frames))
	for _, frame := range frames {
		lines = append(lines, escapeReportText(frame.Function+"@"+frame.File+":"+frameLine(frame.Line), true))
	}
	return strings.Join(lines, "\n")
}

func frameLine(line int) string {
	if line < 0 {
		return "0"
	}
	return strconv.Itoa(line)
}

func attachmentText(step *FailureStep) string {
	target := step
	if target == nil {
		envelope := UnavailableStep(ReasonMissingCompletion)
		target = &envelope
	}
	encoded, err := json.Marshal(target)
	if err != nil {
		envelope := UnavailableStep(ReasonMissingCompletion)
		encoded, _ = json.Marshal(envelope)
	}
	return escapeReportText(string(encoded), false)
}

func escapeReportText(text string, stackLine bool) string {
	if text == "" {
		return ""
	}
	var out strings.Builder
	for _, c := range text {
		writeReportRune(&out, c, stackLine)
	}
	return out.String()
}

func writeReportRune(out *strings.Builder, c rune, stackLine bool) {
	if c == '\n' || c == '\t' {
		out.WriteRune(c)
		return
	}
	if c < 0x20 || c == 0x7f {
		out.WriteRune('�')
		return
	}
	if entity, ok := reportEntity(c, stackLine); ok {
		out.WriteString(entity)
		return
	}
	out.WriteRune(c)
}

func reportEntity(c rune, stackLine bool) (string, bool) {
	switch c {
	case '&':
		return "&amp;", true
	case '<':
		return "&lt;", true
	case '>':
		return "&gt;", true
	case '@':
		if stackLine {
			return "", false
		}
		return "@\u200b", true
	default:
		return "", false
	}
}
