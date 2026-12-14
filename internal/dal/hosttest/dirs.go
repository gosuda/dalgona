package hosttest

import "testing"

type Dirs struct {
	Home  string
	Temp  string
	Cache string
}

func SetDirs(t testing.TB, dirs Dirs) {
	t.Helper()
	setAll(t, dirs.Home, "HOME", "USERPROFILE")
	setAll(t, dirs.Temp, "TMPDIR", "TMP", "TEMP")
	setAll(t, dirs.Cache, "XDG_CACHE_HOME", "LocalAppData")
}

func setAll(t testing.TB, value string, keys ...string) {
	if value == "" {
		return
	}
	for _, key := range keys {
		t.Setenv(key, value)
	}
}
