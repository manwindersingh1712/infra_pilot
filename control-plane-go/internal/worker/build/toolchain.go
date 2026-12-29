package build

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"infrapilot/internal/runtime"
)

// RailpackMiseVersion is the mise release the pinned Railpack uses
// (railpack v0.46.2 core/mise/version.txt). The worker image bakes this
// version (Dockerfile ARG MISE_VERSION, checked by config_test) and startup
// links it where Railpack looks, so Railpack never downloads mise itself.
// Bumping Railpack means re-reading that file and updating this constant, the
// Dockerfile ARG and its MISE_SHA256_* pins together.
const RailpackMiseVersion = "2026.12.12"

// railpackCheckTimeout bounds `railpack --version` at startup.
const railpackCheckTimeout = 30 * time.Second

// versionToken is a whitespace-separated word that starts like a version
// ("0.46.2", "v0.47.0", "0.46.2-rc.1").
var versionToken = regexp.MustCompile(`^v?\d`)

// railpackReportedVersion returns the first version-like word of the output
// with a leading "v" removed, whole: a suffix such as "-rc.1" is kept, so a
// prerelease never equals a release pin (STAFF-4).
func railpackReportedVersion(out string) (string, bool) {
	for _, f := range strings.Fields(out) {
		if versionToken.MatchString(f) {
			return strings.TrimPrefix(f, "v"), true
		}
	}
	return "", false
}

// CheckRailpack runs `<bin> --version` and requires exactly the pinned
// version: the CLI and the BuildKit frontend tag must be the same release.
// The first version-like word of the output is compared whole, so 0.46.20,
// 10.46.2 and 0.46.2-rc.1 do not pass for 0.46.2; "v0.46.2" does.
func CheckRailpack(ctx context.Context, r runtime.Runner, bin, version string) error {
	hint := fmt.Sprintf("run scripts/install-railpack.sh %s ~/bin", version)
	ctx, cancel := context.WithTimeout(ctx, railpackCheckTimeout)
	defer cancel()
	out, err := r.Run(ctx, "", bin, "--version")
	if err != nil {
		return fmt.Errorf("railpack: cannot run %q (RAILPACK_BIN), %s required: %s: %w", bin, version, hint, err)
	}
	got, ok := railpackReportedVersion(out)
	if !ok {
		return fmt.Errorf("railpack: cannot read a version from %q --version (RAILPACK_BIN), %s required: %s", bin, version, hint)
	}
	if got != version {
		return fmt.Errorf("railpack %q found, %s required: %s", got, version, hint)
	}
	return nil
}
