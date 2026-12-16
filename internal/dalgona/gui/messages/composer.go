package messages

func PastedText(lines int) string {
	return counted(lines, "Pasted text · 1 line", "Pasted text · {count} lines")
}
