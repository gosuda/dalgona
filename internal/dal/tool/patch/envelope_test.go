package patch

import "testing"

func TestProfileEnvelopePreservesBodyNewline(t *testing.T) {
	cases := []struct {
		name  string
		build func(ref string) string
		want  string
	}{
		{
			name: "matched envelope with trailing newline",
			build: func(ref string) string {
				return "*** Begin Patch\n" + profileInput("f.txt", ref, "PUT 1:\n+new\n") + "*** End Patch\n"
			},
			want: "new\n",
		},
		{
			name: "matched envelope without trailing newline",
			build: func(ref string) string {
				return "*** Begin Patch\n" + profileInput("f.txt", ref, "PUT 1:\n+new\n") + "*** End Patch"
			},
			want: "new\n",
		},
		{
			name: "unframed body without trailing newline preserves unterminated target",
			build: func(ref string) string {
				return profileInput("f.txt", ref, "PUT 1:\n+new")
			},
			want: "new",
		},
	}
	for _, tc := range cases {
		eachProfile(t, tc.name, func(t *testing.T, style Style) {
			env, cwd := editTestEnv(t)
			writeFixture(t, cwd, "f.txt", "old")
			ref := seedReference(env, "f.txt", "old", true)
			if _, err := runPatch(t, env, style, tc.build(ref)); err != nil {
				t.Fatal(err)
			}
			if actual := readFixture(t, cwd, "f.txt"); actual != tc.want {
				t.Fatalf("wrote %q, want %q", actual, tc.want)
			}
		})
	}
}
