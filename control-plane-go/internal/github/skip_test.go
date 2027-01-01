package github

import "testing"

func TestSkipDeploy(t *testing.T) {
	for msg, want := range map[string]bool{
		"fix: x [skip ci]":              true,
		"[ci skip] fix":                 true,
		"fix\n\nbody text\n[no ci]\n":   true,
		"docs [Skip Deploy] typo":       true,
		"[DEPLOY SKIP]":                 true,
		"chore ***NO_CI***":             true,
		"chore ***no_ci***":             true,
		"a[skip ci]b":                   true,
		"":                              false,
		"skip ci":                       false,
		"[skip  ci]":                    false,
		"[skip-ci]":                     false,
		"[skip ci":                      false,
		"NO_CI":                         false,
		"fix the [ci] skip logic":       false,
		"Deploy [skipped deploy] notes": false,
	} {
		if got := SkipDeploy(msg); got != want {
			t.Errorf("%q: %v, want %v", msg, got, want)
		}
	}
}
