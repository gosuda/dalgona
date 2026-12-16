package messages

func FindNext(matches int) string {
	return counted(matches, "Find next (1 match)", "Find next ({count} matches)")
}
