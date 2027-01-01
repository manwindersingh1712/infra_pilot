package github

import "strings"

var skipMarkers = []string{"[skip ci]", "[ci skip]", "[no ci]", "[skip deploy]", "[deploy skip]", "***no_ci***"}

// SkipDeploy reports whether a commit message asks for no deploy: one of the
// markers anywhere in it, in any letter case.
func SkipDeploy(message string) bool {
	m := strings.ToLower(message)
	for _, s := range skipMarkers {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}
