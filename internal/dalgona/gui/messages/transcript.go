package messages

func FoldedLines(n int) string {
	return counted(n, "… 1 more line folded", "… {count} more lines folded")
}

func MoreLines(n int) string {
	return counted(n, "… 1 more line", "… {count} more lines")
}
